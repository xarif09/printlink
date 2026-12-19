package main

// PrintLink engine v2: many groups per device, per-member permissions, shared printers
// and folders owned by the group owner, one inbox per device on the vault, and direct
// LAN delivery when two devices can reach each other.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- shared documents ----------

type Perm struct {
	Print    bool `json:"print"`
	Color    bool `json:"color"`
	Browse   bool `json:"browse"`
	Download bool `json:"download"`
	Upload   bool `json:"upload"`
	Delete   bool `json:"delete"`
}

var defaultPerm = Perm{Print: true, Browse: true, Download: true}
var ownerPerm = Perm{true, true, true, true, true, true}

type Member struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BoxPub  string `json:"box_pub"`
	SignPub string `json:"sign_pub"`
	Role    string `json:"role"` // owner, member
	Perm    Perm   `json:"perm"`
}

type FolderInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type GroupDoc struct {
	Name      string       `json:"name"`
	OwnerSign string       `json:"owner_sign"`
	Owner     string       `json:"owner"`
	Members   []Member     `json:"members"`
	Printers  []string     `json:"printers"`
	Folders   []FolderInfo `json:"folders"`
	Ver       int64        `json:"ver"`
}

type DeviceDoc struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	LAN      []string  `json:"lan"`
	Printers []Printer `json:"printers"`
	Seen     int64     `json:"seen"`
}

type JoinReq struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BoxPub  string `json:"box_pub"`
	SignPub string `json:"sign_pub"`
	TS      int64  `json:"ts"`
}

// Msg travels inside an encrypted envelope: [4 len][Msg json][payload].
type Msg struct {
	Kind    string          `json:"kind"` // join, approved, notify, print, fs, reply
	ID      string          `json:"id"`
	Group   string          `json:"group,omitempty"`
	Corr    string          `json:"corr,omitempty"`
	Op      string          `json:"op,omitempty"`
	Folder  string          `json:"folder,omitempty"`
	Path    string          `json:"path,omitempty"`
	To      string          `json:"to,omitempty"`
	Off     int64           `json:"off,omitempty"`
	Len     int64           `json:"len,omitempty"`
	Total   int64           `json:"total,omitempty"`
	Final   bool            `json:"final,omitempty"`
	Printer string          `json:"printer,omitempty"`
	Opts    PrintOpts       `json:"opts,omitempty"`
	Name    string          `json:"name,omitempty"`
	BoxPub  string          `json:"box_pub,omitempty"`
	SignPub string          `json:"sign_pub,omitempty"`
	Err     string          `json:"err,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// ---------- local config ----------

type GroupCfg struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OwnerSign string `json:"owner_sign"`
	Pending   bool   `json:"pending"`
}

type JobRec struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Peer  string `json:"peer"`
	What  string `json:"what"`
	File  string `json:"file"`
	State string `json:"state"` // working, done, error
	Msg   string `json:"msg"`
	TS    int64  `json:"ts"`
}

type Config struct {
	DeviceID string                       `json:"device_id"`
	Name     string                       `json:"name"`
	Keys     Keys                         `json:"keys"`
	Vault    string                       `json:"vault"`
	Groups   []*GroupCfg                  `json:"groups"`
	Folders  map[string]map[string]string `json:"folders"`  // gid -> folder id -> local path (owner)
	PrintDef map[string]PrintOpts         `json:"print_defaults"` // gid|printer -> defaults for jobs from other programs
	Requests map[string][]JoinReq         `json:"requests"` // gid -> pending join requests (owner)
	Jobs     []JobRec                     `json:"jobs"`
	// v1 fields, read once for migration
	Central *Central   `json:"central,omitempty"`
	Group   *GroupCfg1 `json:"group,omitempty"`
}

type Central struct {
	Repo  string `json:"repo"`
	Token string `json:"token,omitempty"`
}

type GroupCfg1 struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OwnerSign string `json:"owner_sign"`
	Pending   bool   `json:"pending"`
}

func dataDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	d := filepath.Join(base, "PrintLink")
	os.MkdirAll(d, 0700)
	return d
}

const maxGroups = 30

// ---------- node ----------

type Node struct {
	mu       sync.Mutex
	cfg      Config
	vault    *GH
	groups   map[string]*GroupDoc
	gsha     map[string]string
	gread    map[string]time.Time
	devices  map[string]DeviceDoc
	myPrint  []Printer
	lanPort  int
	lanAddrs []string
	pending  map[string]chan reply
	lanOK    map[string]lanCache
	logs     []string
	lastPub  time.Time
	lastDev  time.Time
	lastScan time.Time
	keepDone bool
	wake     chan struct{}
	fast     int32
}

type reply struct {
	m       Msg
	payload []byte
}

type lanCache struct {
	addr string
	at   time.Time
}

var node *Node

func logf(f string, a ...any) {
	s := time.Now().Format("15:04:05 ") + fmt.Sprintf(f, a...)
	fmt.Println(s)
	if node == nil {
		return
	}
	node.mu.Lock()
	node.logs = append(node.logs, s)
	if len(node.logs) > 200 {
		node.logs = node.logs[len(node.logs)-200:]
	}
	node.mu.Unlock()
}

func loadNode() *Node {
	n := &Node{groups: map[string]*GroupDoc{}, gsha: map[string]string{}, gread: map[string]time.Time{},
		devices: map[string]DeviceDoc{}, pending: map[string]chan reply{}, lanOK: map[string]lanCache{}, wake: make(chan struct{}, 1)}
	p := filepath.Join(dataDir(), "config.json")
	if d, err := os.ReadFile(p); err == nil {
		json.Unmarshal(d, &n.cfg)
	}
	if n.cfg.DeviceID == "" {
		n.cfg.DeviceID = randID(10)
		n.cfg.Keys = newKeys()
		h, _ := os.Hostname()
		n.cfg.Name = h
	}
	if n.cfg.Folders == nil {
		n.cfg.Folders = map[string]map[string]string{}
	}
	if n.cfg.PrintDef == nil {
		n.cfg.PrintDef = map[string]PrintOpts{}
	}
	if n.cfg.Requests == nil {
		n.cfg.Requests = map[string][]JoinReq{}
	}
	// migrate v1
	if n.cfg.Vault == "" && n.cfg.Central != nil && strings.HasPrefix(n.cfg.Central.Repo, "https://") {
		n.cfg.Vault = n.cfg.Central.Repo
	}
	if n.cfg.Group != nil {
		g := n.cfg.Group
		n.cfg.Groups = append(n.cfg.Groups, &GroupCfg{ID: g.ID, Name: g.Name, OwnerSign: g.OwnerSign, Pending: g.Pending})
		n.cfg.Group = nil
	}
	n.cfg.Central = nil
	if n.cfg.Vault == "" {
		if c := embeddedCentral(); c != nil {
			n.cfg.Vault = c.Repo
		}
	}
	n.vault = &GH{Repo: n.cfg.Vault}
	n.saveLocked()
	return n
}

func (n *Node) saveLocked() {
	d, _ := json.MarshalIndent(n.cfg, "", " ")
	p := filepath.Join(dataDir(), "config.json")
	os.WriteFile(p+".tmp", d, 0600)
	os.Rename(p+".tmp", p)
}

func (n *Node) poke() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

func (n *Node) gcfg(gid string) *GroupCfg {
	for _, g := range n.cfg.Groups {
		if g.ID == gid {
			return g
		}
	}
	return nil
}

func (n *Node) isOwner(gid string) bool {
	g := n.gcfg(gid)
	return g != nil && g.OwnerSign == n.cfg.Keys.SignPub()
}

func memberOf(doc *GroupDoc, id string) *Member {
	if doc == nil {
		return nil
	}
	for i := range doc.Members {
		if doc.Members[i].ID == id {
			return &doc.Members[i]
		}
	}
	return nil
}

func (n *Node) me() Member {
	return Member{ID: n.cfg.DeviceID, Name: n.cfg.Name, BoxPub: n.cfg.Keys.BoxPub(), SignPub: n.cfg.Keys.SignPub()}
}

func groupPath(gid string) string { return "groups/" + gid + "/group.json" }

func normalizeCode(code string) string {
	code = strings.ToLower(code)
	var b strings.Builder
	for _, r := range code {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatCode(id string) string {
	id = strings.ToUpper(id)
	if len(id) == 8 {
		return id[:4] + "-" + id[4:]
	}
	return id
}

// ---------- groups ----------

func (n *Node) CreateGroup(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return "", errors.New("ชื่อกลุ่มต้องยาว 1–60 ตัวอักษร")
	}
	n.mu.Lock()
	owned := 0
	for _, g := range n.cfg.Groups {
		if g.OwnerSign == n.cfg.Keys.SignPub() {
			owned++
		}
	}
	if len(n.cfg.Groups) >= maxGroups {
		n.mu.Unlock()
		return "", fmt.Errorf("มีกลุ่มครบ %d กลุ่มแล้ว", maxGroups)
	}
	m := n.me()
	m.Role, m.Perm = "owner", ownerPerm
	doc := GroupDoc{Name: name, OwnerSign: m.SignPub, Owner: m.ID, Members: []Member{m}, Ver: time.Now().Unix()}
	data, _ := sealJSON(n.cfg.Keys, doc)
	n.mu.Unlock()
	gid := randID(8)
	if err := n.vault.Put(groupPath(gid), data, "", "create group"); err != nil {
		return "", err
	}
	n.mu.Lock()
	n.cfg.Groups = append(n.cfg.Groups, &GroupCfg{ID: gid, Name: name, OwnerSign: m.SignPub})
	n.groups[gid] = &doc
	n.saveLocked()
	n.mu.Unlock()
	logf("สร้างกลุ่ม \"%s\" (รหัส %s)", name, formatCode(gid))
	return gid, nil
}

// updateGroup changes an owned group's document and tells members.
func (n *Node) updateGroup(gid string, f func(*GroupDoc) error) error {
	if !n.isOwner(gid) {
		return errors.New("เฉพาะเจ้าของกลุ่ม")
	}
	for try := 0; try < 3; try++ {
		data, sha, err := n.vault.Get(groupPath(gid))
		if err != nil {
			return err
		}
		var doc GroupDoc
		if err := openJSON(data, n.cfg.Keys.SignPub(), &doc); err != nil {
			return err
		}
		if err := f(&doc); err != nil {
			return err
		}
		doc.Ver = time.Now().Unix()
		out, _ := sealJSON(n.cfg.Keys, doc)
		if err := n.vault.Put(groupPath(gid), out, sha, "update group"); err != nil {
			continue
		}
		n.mu.Lock()
		n.groups[gid] = &doc
		if gc := n.gcfg(gid); gc != nil {
			gc.Name = doc.Name
		}
		n.saveLocked()
		n.mu.Unlock()
		go n.notifyMembers(gid, &doc)
		return nil
	}
	return errors.New("บันทึกข้อมูลกลุ่มไม่สำเร็จ")
}

func (n *Node) notifyMembers(gid string, doc *GroupDoc) {
	for _, m := range doc.Members {
		if m.ID != n.cfg.DeviceID {
			n.send(m.ID, m.BoxPub, Msg{Kind: "notify", ID: newMsgID(), Group: gid}, nil)
		}
	}
}

func (n *Node) RenameGroup(gid, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return errors.New("ชื่อกลุ่มต้องยาว 1–60 ตัวอักษร")
	}
	return n.updateGroup(gid, func(d *GroupDoc) error { d.Name = name; return nil })
}

func (n *Node) DeleteGroup(gid string) error {
	if !n.isOwner(gid) {
		return errors.New("เฉพาะเจ้าของกลุ่ม")
	}
	n.mu.Lock()
	doc := n.groups[gid]
	n.mu.Unlock()
	if doc != nil {
		n.notifyMembers(gid, doc) // members will find the group gone
	}
	if _, sha, err := n.vault.Get(groupPath(gid)); err == nil {
		n.vault.Delete(groupPath(gid), sha, "delete group")
	}
	n.dropGroup(gid)
	logf("ลบกลุ่มแล้ว")
	return nil
}

func (n *Node) dropGroup(gid string) {
	n.mu.Lock()
	for i, g := range n.cfg.Groups {
		if g.ID == gid {
			n.cfg.Groups = append(n.cfg.Groups[:i], n.cfg.Groups[i+1:]...)
			break
		}
	}
	delete(n.groups, gid)
	delete(n.cfg.Folders, gid)
	delete(n.cfg.Requests, gid)
	n.saveLocked()
	n.mu.Unlock()
}

func (n *Node) Leave(gid string) error {
	if n.isOwner(gid) {
		return errors.New("เจ้าของกลุ่มออกไม่ได้ ใช้ \"ลบกลุ่ม\" แทน")
	}
	n.mu.Lock()
	doc := n.groups[gid]
	n.mu.Unlock()
	if doc != nil {
		if o := memberOf(doc, doc.Owner); o != nil {
			n.send(o.ID, o.BoxPub, Msg{Kind: "leave", ID: newMsgID(), Group: gid}, nil)
		}
	}
	n.dropGroup(gid)
	logf("ออกจากกลุ่มแล้ว")
	return nil
}

func (n *Node) Join(code string) error {
	gid := normalizeCode(code)
	if len(gid) != 8 {
		return errors.New("รหัสกลุ่มต้องมี 8 ตัว")
	}
	n.mu.Lock()
	if n.gcfg(gid) != nil {
		n.mu.Unlock()
		return errors.New("เครื่องนี้อยู่ในกลุ่มนี้แล้ว")
	}
	if len(n.cfg.Groups) >= maxGroups {
		n.mu.Unlock()
		return fmt.Errorf("มีกลุ่มครบ %d กลุ่มแล้ว", maxGroups)
	}
	n.mu.Unlock()
	data, _, err := n.vault.Get(groupPath(gid))
	if err == ErrNotFound {
		return errors.New("ไม่พบกลุ่มรหัส " + formatCode(gid))
	}
	if err != nil {
		return err
	}
	var sg Signed
	var doc GroupDoc
	if json.Unmarshal(data, &sg) != nil || json.Unmarshal(sg.Payload, &doc) != nil || doc.OwnerSign == "" {
		return errors.New("ข้อมูลกลุ่มไม่ถูกต้อง")
	}
	if err := openJSON(data, doc.OwnerSign, &doc); err != nil {
		return err
	}
	owner := memberOf(&doc, doc.Owner)
	if owner == nil {
		return errors.New("ข้อมูลกลุ่มไม่ถูกต้อง")
	}
	m := n.me()
	if err := n.send(owner.ID, owner.BoxPub, Msg{Kind: "join", ID: newMsgID(), Group: gid, Name: m.Name, BoxPub: m.BoxPub, SignPub: m.SignPub}, nil); err != nil {
		return err
	}
	n.mu.Lock()
	n.cfg.Groups = append(n.cfg.Groups, &GroupCfg{ID: gid, Name: doc.Name, OwnerSign: doc.OwnerSign, Pending: true})
	n.groups[gid] = &doc
	n.saveLocked()
	n.mu.Unlock()
	logf("ส่งคำขอเข้ากลุ่ม \"%s\" แล้ว รออนุมัติ", doc.Name)
	return nil
}

func (n *Node) Approve(gid, id string, ok bool) error {
	n.mu.Lock()
	var req *JoinReq
	for _, r := range n.cfg.Requests[gid] {
		if r.ID == id {
			r := r
			req = &r
		}
	}
	n.mu.Unlock()
	if req == nil {
		return errors.New("ไม่พบคำขอ")
	}
	if ok {
		err := n.updateGroup(gid, func(d *GroupDoc) error {
			if memberOf(d, req.ID) == nil {
				d.Members = append(d.Members, Member{ID: req.ID, Name: req.Name, BoxPub: req.BoxPub, SignPub: req.SignPub, Role: "member", Perm: defaultPerm})
			}
			return nil
		})
		if err != nil {
			return err
		}
		n.send(req.ID, req.BoxPub, Msg{Kind: "notify", ID: newMsgID(), Group: gid}, nil)
		logf("อนุมัติ %s เข้ากลุ่มแล้ว", req.Name)
	}
	n.mu.Lock()
	rs := n.cfg.Requests[gid]
	for i := range rs {
		if rs[i].ID == id {
			n.cfg.Requests[gid] = append(rs[:i], rs[i+1:]...)
			break
		}
	}
	n.saveLocked()
	n.mu.Unlock()
	return nil
}

func (n *Node) RemoveMember(gid, id string) error {
	if id == n.cfg.DeviceID {
		return errors.New("นำเจ้าของกลุ่มออกไม่ได้")
	}
	var removed *Member
	err := n.updateGroup(gid, func(d *GroupDoc) error {
		for i, m := range d.Members {
			if m.ID == id {
				mm := m
				removed = &mm
				d.Members = append(d.Members[:i], d.Members[i+1:]...)
				return nil
			}
		}
		return errors.New("ไม่พบสมาชิก")
	})
	if err == nil && removed != nil {
		n.send(removed.ID, removed.BoxPub, Msg{Kind: "notify", ID: newMsgID(), Group: gid}, nil)
	}
	return err
}

func (n *Node) SetPerm(gid, id string, p Perm) error {
	return n.updateGroup(gid, func(d *GroupDoc) error {
		m := memberOf(d, id)
		if m == nil {
			return errors.New("ไม่พบสมาชิก")
		}
		if m.Role == "owner" {
			return errors.New("สิทธิ์ของเจ้าของกลุ่มแก้ไม่ได้")
		}
		m.Perm = p
		return nil
	})
}

func (n *Node) SetPrinters(gid string, names []string) error {
	n.mu.Lock()
	have := map[string]bool{}
	for _, p := range n.myPrint {
		have[p.Name] = true
	}
	n.mu.Unlock()
	var keep []string
	for _, nm := range names {
		if have[nm] {
			keep = append(keep, nm)
		}
	}
	sort.Strings(keep)
	err := n.updateGroup(gid, func(d *GroupDoc) error { d.Printers = keep; return nil })
	if err == nil {
		n.mu.Lock()
		n.lastPub = time.Time{}
		n.mu.Unlock()
		n.poke()
	}
	return err
}

type FolderShare struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

func (n *Node) SetFolders(gid string, fs []FolderShare) error {
	local := map[string]string{}
	var pub []FolderInfo
	seen := map[string]bool{}
	for _, f := range fs {
		f.Path = filepath.Clean(strings.TrimSpace(f.Path))
		st, err := os.Stat(f.Path)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("ไม่พบโฟลเดอร์ %s", f.Path)
		}
		if f.Name = strings.TrimSpace(f.Name); f.Name == "" {
			f.Name = filepath.Base(f.Path)
		}
		if seen[strings.ToLower(f.Name)] {
			return fmt.Errorf("ชื่อโฟลเดอร์ \"%s\" ซ้ำกัน", f.Name)
		}
		seen[strings.ToLower(f.Name)] = true
		if f.ID == "" {
			f.ID = randID(6)
		}
		local[f.ID] = f.Path
		pub = append(pub, FolderInfo{ID: f.ID, Name: f.Name})
	}
	err := n.updateGroup(gid, func(d *GroupDoc) error { d.Folders = pub; return nil })
	if err == nil {
		n.mu.Lock()
		n.cfg.Folders[gid] = local
		n.saveLocked()
		n.mu.Unlock()
	}
	return err
}

// ---------- transport ----------

func newMsgID() string {
	return time.Now().Format("060102150405") + "-" + randID(8)
}

func packMsg(m Msg, payload []byte) []byte {
	j, _ := json.Marshal(m)
	out := make([]byte, 4, 4+len(j)+len(payload))
	binary.BigEndian.PutUint32(out, uint32(len(j)))
	return append(append(out, j...), payload...)
}

func unpackMsg(plain []byte) (Msg, []byte, error) {
	var m Msg
	if len(plain) < 4 {
		return m, nil, errors.New("bad msg")
	}
	l := binary.BigEndian.Uint32(plain)
	if int(l) > len(plain)-4 {
		return m, nil, errors.New("bad msg")
	}
	if err := json.Unmarshal(plain[4:4+l], &m); err != nil {
		return m, nil, err
	}
	return m, plain[4+l:], nil
}

// send delivers a message: directly over the LAN when the peer answers there, otherwise via the vault inbox.
func (n *Node) send(toID, toBox string, m Msg, payload []byte) error {
	env, err := encryptJob(n.cfg.Keys, n.cfg.DeviceID, toBox, packMsg(m, payload))
	if err != nil {
		return err
	}
	if addr := n.lanAddr(toID); addr != "" && os.Getenv("PRINTLINK_NOLAN") == "" {
		resp, err := lanClient.Post("http://"+addr+"/lan/msg", "application/octet-stream", bytes.NewReader(env))
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 {
				if len(body) > 0 {
					go n.receive(body, false)
				}
				return nil
			}
		}
		n.mu.Lock()
		delete(n.lanOK, toID)
		n.mu.Unlock()
	}
	return n.vault.Put("inbox/"+toID+"/"+m.ID+".bin", env, "", "msg")
}

// request sends m and waits for the reply.
func (n *Node) request(toID, toBox string, m Msg, payload []byte, timeout time.Duration) (Msg, []byte, error) {
	m.ID = newMsgID()
	ch := make(chan reply, 1)
	n.mu.Lock()
	n.pending[m.ID] = ch
	n.fast++
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pending, m.ID)
		n.fast--
		n.mu.Unlock()
	}()
	if err := n.send(toID, toBox, m, payload); err != nil {
		return Msg{}, nil, err
	}
	n.poke()
	select {
	case r := <-ch:
		if r.m.Err != "" {
			return r.m, r.payload, errors.New(r.m.Err)
		}
		return r.m, r.payload, nil
	case <-time.After(timeout):
		return Msg{}, nil, errors.New("เครื่องปลายทางไม่ตอบ (อาจปิดเครื่องหรือไม่ได้ต่อเน็ต)")
	}
}

// receive opens an envelope and handles it. For LAN calls the reply envelope is returned
// so it can go back in the same HTTP response.
func (n *Node) receive(env []byte, viaLAN bool) []byte {
	h, ct, err := parseJob(env)
	if err != nil {
		return nil
	}
	plain, err := decryptJob(n.cfg.Keys, h, ct)
	if err != nil {
		return nil
	}
	m, payload, err := unpackMsg(plain)
	if err != nil {
		return nil
	}
	// identify sender: group member (signature must match) or a join request (self-signed)
	var sender *Member
	n.mu.Lock()
	if doc := n.groups[m.Group]; doc != nil {
		if s := memberOf(doc, h.From); s != nil {
			ss := *s
			sender = &ss
		}
	}
	n.mu.Unlock()
	switch {
	case m.Kind == "join":
		if !verify(m.SignPub, ct, h.Sig) || h.From == "" {
			return nil
		}
		n.onJoin(m, h.From)
		return nil
	case sender == nil:
		if m.Kind == "notify" { // may be our approval or removal: refresh that group
			n.mu.Lock()
			n.gread[m.Group] = time.Time{}
			n.mu.Unlock()
			n.poke()
		}
		return nil
	case !verify(sender.SignPub, ct, h.Sig):
		return nil
	}
	switch m.Kind {
	case "reply":
		n.mu.Lock()
		ch := n.pending[m.Corr]
		n.mu.Unlock()
		if ch != nil {
			ch <- reply{m, payload}
		}
		return nil
	case "notify":
		n.mu.Lock()
		n.gread[m.Group] = time.Time{}
		n.mu.Unlock()
		n.poke()
		return nil
	case "leave":
		if n.isOwner(m.Group) {
			go n.RemoveMember(m.Group, sender.ID)
		}
		return nil
	}
	// requests to the owner
	r, rp := n.serve(m, payload, sender)
	r.Kind, r.Corr, r.Group = "reply", m.ID, m.Group
	if r.ID == "" {
		r.ID = newMsgID()
	}
	if viaLAN {
		env, _ := encryptJob(n.cfg.Keys, n.cfg.DeviceID, sender.BoxPub, packMsg(r, rp))
		return env
	}
	n.send(sender.ID, sender.BoxPub, r, rp)
	return nil
}

func (n *Node) onJoin(m Msg, from string) {
	if !n.isOwner(m.Group) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if memberOf(n.groups[m.Group], from) != nil {
		return
	}
	for _, r := range n.cfg.Requests[m.Group] {
		if r.ID == from {
			return
		}
	}
	name := strings.TrimSpace(m.Name)
	if name == "" || len([]rune(name)) > 40 {
		name = from
	}
	n.cfg.Requests[m.Group] = append(n.cfg.Requests[m.Group], JoinReq{ID: from, Name: name, BoxPub: m.BoxPub, SignPub: m.SignPub, TS: time.Now().Unix()})
	n.saveLocked()
	go logf("มีคำขอเข้ากลุ่มจาก %s", name)
}

// ---------- serving requests (owner side) ----------

func (n *Node) serve(m Msg, payload []byte, s *Member) (Msg, []byte) {
	if !n.isOwner(m.Group) {
		return Msg{Err: "เครื่องนี้ไม่ใช่เจ้าของกลุ่ม"}, nil
	}
	n.mu.Lock()
	doc := n.groups[m.Group]
	n.mu.Unlock()
	if doc == nil {
		return Msg{Err: "ไม่พบกลุ่ม"}, nil
	}
	p := s.Perm
	switch m.Kind {
	case "print":
		if !p.Print {
			return Msg{Err: "ไม่มีสิทธิ์พิมพ์"}, nil
		}
		ok := false
		for _, pn := range doc.Printers {
			if pn == m.Printer {
				ok = true
			}
		}
		if !ok {
			return Msg{Err: "เครื่องพิมพ์นี้ไม่ได้แชร์ในกลุ่มนี้"}, nil
		}
		if m.Opts.Color && !p.Color {
			m.Opts.Color = false
		}
		m.Opts.Printer = m.Printer
		err := n.printLocal(m.ID, m.Opts, payload)
		n.addJob(JobRec{ID: m.ID, Group: m.Group, Peer: s.Name, What: "รับงานพิมพ์ → " + m.Printer, File: m.Opts.File, State: stateOf(err), Msg: errText(err), TS: time.Now().Unix()})
		if err != nil {
			return Msg{Err: err.Error()}, nil
		}
		return Msg{}, nil
	case "fs":
		return n.serveFS(m, payload, s, doc)
	}
	return Msg{Err: "ไม่รู้จักคำสั่ง"}, nil
}

func stateOf(err error) string {
	if err != nil {
		return "error"
	}
	return "done"
}

func errText(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

func (n *Node) addJob(j JobRec) {
	n.mu.Lock()
	for i := range n.cfg.Jobs {
		if n.cfg.Jobs[i].ID == j.ID {
			n.cfg.Jobs[i] = j
			n.saveLocked()
			n.mu.Unlock()
			return
		}
	}
	n.cfg.Jobs = append([]JobRec{j}, n.cfg.Jobs...)
	if len(n.cfg.Jobs) > 100 {
		n.cfg.Jobs = n.cfg.Jobs[:100]
	}
	n.saveLocked()
	n.mu.Unlock()
}

var allowedPrintExt = map[string]bool{".pdf": true, ".jpg": true, ".jpeg": true, ".png": true}

func (n *Node) printLocal(id string, o PrintOpts, data []byte) error {
	n.mu.Lock()
	found := false
	for _, p := range n.myPrint {
		if p.Name == o.Printer {
			found = true
		}
	}
	n.mu.Unlock()
	if !found {
		return errors.New("ไม่พบเครื่องพิมพ์ " + o.Printer)
	}
	ext := strings.ToLower(filepath.Ext(o.File))
	if !allowedPrintExt[ext] {
		return errors.New("รองรับเฉพาะ PDF, JPG, PNG")
	}
	if ext == ".pdf" && !bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF")) {
		return errors.New("ไฟล์ PDF ไม่ถูกต้อง")
	}
	tmp := filepath.Join(os.TempDir(), "printlink-"+normalizeCode(id)+ext)
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return printFile(tmp, o)
}

// ---------- sync loop ----------

func (n *Node) Run() {
	n.startLAN()
	go n.inboxLoop()
	for {
		n.tick()
		n.mu.Lock()
		wait := 5 * time.Second
		if n.fast > 0 {
			wait = 1500 * time.Millisecond
		}
		n.mu.Unlock()
		if until := time.Unix(rateLimitedUntil.Load(), 0); time.Now().Before(until) {
			wait = time.Until(until)
		} else if p, _ := ghProblem.Load().(string); p != "" {
			wait = 20 * time.Second
		}
		select {
		case <-n.wake:
		case <-time.After(wait):
		}
	}
}

func (n *Node) refreshPrinters() {
	ps, err := listPrinters()
	if err != nil {
		return
	}
	var real []Printer
	for _, p := range ps { // never offer our own virtual printers for sharing
		if !strings.HasPrefix(p.Name, vpPrefix) {
			real = append(real, p)
		}
	}
	ps = real
	n.mu.Lock()
	if len(ps) != len(n.myPrint) {
		n.lastPub = time.Time{}
	}
	n.myPrint = ps
	n.mu.Unlock()
}

func (n *Node) tick() {
	if time.Since(n.lastScan) > 30*time.Second {
		n.lastScan = time.Now()
		n.refreshPrinters()
	}
	if !strings.HasPrefix(n.cfg.Vault, "https://") {
		return
	}
	// group documents (every 30 s, or right away after a notify)
	n.mu.Lock()
	var due []*GroupCfg
	for _, g := range n.cfg.Groups {
		if time.Since(n.gread[g.ID]) > 30*time.Second {
			gg := *g
			due = append(due, &gg)
		}
	}
	n.mu.Unlock()
	for _, g := range due {
		n.readGroup(g)
	}
	// 3. heartbeat with printers and LAN addresses (every 5 min or on change)
	n.mu.Lock()
	needPub := time.Since(n.lastPub) > 5*time.Minute
	needDev := time.Since(n.lastDev) > 60*time.Second
	n.mu.Unlock()
	if needPub {
		n.publishDevice()
	}
	if needDev {
		n.readDevices()
	}
}

// inboxLoop checks this device's inbox on its own, so slow housekeeping never delays messages.
func (n *Node) inboxLoop() {
	for {
		if strings.HasPrefix(n.cfg.Vault, "https://") {
			n.readInbox()
		}
		n.mu.Lock()
		wait := 4 * time.Second
		if n.fast > 0 {
			wait = 1200 * time.Millisecond
		}
		n.mu.Unlock()
		if until := time.Unix(rateLimitedUntil.Load(), 0); time.Now().Before(until) {
			wait = time.Until(until)
		}
		time.Sleep(wait)
	}
}

func (n *Node) readInbox() {
	n.mu.Lock()
	id, kept := n.cfg.DeviceID, n.keepDone
	n.mu.Unlock()
	if !kept {
		if _, _, err := n.vault.Get("inbox/" + id + "/.keep"); err == ErrNotFound {
			n.vault.Put("inbox/"+id+"/.keep", []byte("."), "", "init")
		}
		n.mu.Lock()
		n.keepDone = true
		n.mu.Unlock()
	}
	es, err := n.vault.List("inbox/" + id)
	if err != nil {
		return
	}
	sort.Slice(es, func(i, j int) bool { return es[i].Name < es[j].Name })
	for _, e := range es {
		if !strings.HasSuffix(e.Name, ".bin") {
			continue
		}
		env, _, err := n.vault.Get(e.Path)
		if err != nil {
			continue
		}
		go n.vault.Delete(e.Path, e.Sha, "taken")
		go n.receive(env, false)
	}
}

func (n *Node) readGroup(g *GroupCfg) {
	data, sha, err := n.vault.Get(groupPath(g.ID))
	n.mu.Lock()
	n.gread[g.ID] = time.Now()
	n.mu.Unlock()
	if err == ErrNotFound {
		if g.OwnerSign != n.cfg.Keys.SignPub() {
			logf("กลุ่ม \"%s\" ถูกลบโดยเจ้าของ", g.Name)
			n.dropGroup(g.ID)
		}
		return
	}
	if err != nil {
		return
	}
	var doc GroupDoc
	if err := openJSON(data, g.OwnerSign, &doc); err != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.groups[g.ID], n.gsha[g.ID] = &doc, sha
	gc := n.gcfg(g.ID)
	if gc == nil {
		return
	}
	gc.Name = doc.Name
	in := memberOf(&doc, n.cfg.DeviceID) != nil
	if gc.Pending && in {
		vprintPoke()
		gc.Pending = false
		n.lastPub = time.Time{}
		n.saveLocked()
		go logf("ได้รับอนุมัติเข้ากลุ่ม \"%s\" แล้ว", doc.Name)
	} else if !gc.Pending && !in {
		go func() {
			logf("เครื่องนี้ถูกนำออกจากกลุ่ม \"%s\"", doc.Name)
			n.dropGroup(g.ID)
		}()
	}
}

func (n *Node) publishDevice() {
	n.mu.Lock()
	shared := map[string]bool{}
	for _, g := range n.cfg.Groups {
		if d := n.groups[g.ID]; d != nil && g.OwnerSign == n.cfg.Keys.SignPub() {
			for _, p := range d.Printers {
				shared[p] = true
			}
		}
	}
	var ps []Printer
	for _, p := range n.myPrint {
		if shared[p.Name] {
			ps = append(ps, p)
		}
	}
	doc := DeviceDoc{ID: n.cfg.DeviceID, Name: n.cfg.Name, LAN: n.lanAddrs, Printers: ps, Seen: time.Now().Unix()}
	data, _ := sealJSON(n.cfg.Keys, doc)
	n.lastPub = time.Now()
	n.devices[doc.ID] = doc
	n.mu.Unlock()
	path := "devices/" + doc.ID + ".json"
	_, sha, err := n.vault.Get(path)
	if err != nil && err != ErrNotFound {
		return
	}
	n.vault.Put(path, data, sha, "heartbeat")
}

func (n *Node) readDevices() {
	n.mu.Lock()
	keys := map[string]string{}
	for _, d := range n.groups {
		for _, m := range d.Members {
			if m.ID != n.cfg.DeviceID {
				keys[m.ID] = m.SignPub
			}
		}
	}
	n.lastDev = time.Now()
	n.mu.Unlock()
	for id, sp := range keys {
		data, _, err := n.vault.Get("devices/" + id + ".json")
		if err != nil {
			continue
		}
		var doc DeviceDoc
		if openJSON(data, sp, &doc) == nil && doc.ID == id {
			n.mu.Lock()
			n.devices[id] = doc
			n.mu.Unlock()
		}
	}
}

func (n *Node) online(id string) bool {
	if id == n.cfg.DeviceID {
		return true
	}
	d, ok := n.devices[id]
	return ok && time.Since(time.Unix(d.Seen, 0)) < 12*time.Minute
}

// ---------- LAN ----------

var lanClient = &http.Client{Timeout: 10 * time.Minute}

func (n *Node) startLAN() {
	if os.Getenv("PRINTLINK_NOLAN") != "" { // test switch: internet only
		return
	}
	var ln net.Listener
	var err error
	for p := 8641; p <= 8650; p++ {
		if ln, err = net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p)); err == nil {
			n.lanPort = p
			break
		}
	}
	if ln == nil {
		logf("เปิดช่องทางแลนไม่ได้ — ใช้อินเทอร์เน็ตอย่างเดียว")
		return
	}
	var addrs []string
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && ip.IP.IsPrivate() {
			addrs = append(addrs, fmt.Sprintf("%s:%d", ip.IP, n.lanPort))
		}
	}
	n.mu.Lock()
	n.lanAddrs = addrs
	n.mu.Unlock()
	mux := http.NewServeMux()
	mux.HandleFunc("/lan/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(n.cfg.DeviceID))
	})
	mux.HandleFunc("/lan/msg", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "POST", 405)
			return
		}
		env, err := io.ReadAll(io.LimitReader(r.Body, 80<<20))
		if err != nil {
			return
		}
		w.Write(n.receive(env, true))
	})
	go http.Serve(ln, mux)
}

var pingClient = &http.Client{Timeout: 700 * time.Millisecond}

// lanAddr returns a LAN address where the peer answers, cached for a minute.
func (n *Node) lanAddr(id string) string {
	n.mu.Lock()
	c, ok := n.lanOK[id]
	d, have := n.devices[id]
	var signPub string
	for _, g := range n.groups {
		if m := memberOf(g, id); m != nil {
			signPub = m.SignPub
		}
	}
	n.mu.Unlock()
	if ok && (c.addr != "" && time.Since(c.at) < time.Minute || c.addr == "" && time.Since(c.at) < 15*time.Second) {
		return c.addr
	}
	if !have && signPub != "" { // first contact: fetch the peer's addresses now
		if data, _, err := n.vault.Get("devices/" + id + ".json"); err == nil {
			var doc DeviceDoc
			if openJSON(data, signPub, &doc) == nil && doc.ID == id {
				d = doc
				n.mu.Lock()
				n.devices[id] = doc
				n.mu.Unlock()
			}
		}
	}
	found := ""
	for _, a := range d.LAN {
		resp, err := pingClient.Get("http://" + a + "/lan/ping")
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		if string(b) == id {
			found = a
			break
		}
	}
	n.mu.Lock()
	n.lanOK[id] = lanCache{found, time.Now()}
	n.mu.Unlock()
	return found
}

// ---------- client-side actions ----------

func (n *Node) ownerOf(gid string) (*Member, *GroupDoc, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	gc := n.gcfg(gid)
	doc := n.groups[gid]
	if gc == nil || doc == nil {
		return nil, nil, errors.New("ไม่พบกลุ่ม")
	}
	if gc.Pending {
		return nil, nil, errors.New("ยังรออนุมัติเข้ากลุ่ม")
	}
	o := memberOf(doc, doc.Owner)
	if o == nil {
		return nil, nil, errors.New("ข้อมูลกลุ่มไม่ถูกต้อง")
	}
	oo := *o
	return &oo, doc, nil
}

func (n *Node) Print(gid, printer string, o PrintOpts, file string, data []byte) error {
	owner, _, err := n.ownerOf(gid)
	if err != nil {
		return err
	}
	o.File = file
	id := newMsgID()
	n.addJob(JobRec{ID: id, Group: gid, Peer: owner.Name, What: "พิมพ์ → " + printer, File: file, State: "working", TS: time.Now().Unix()})
	if owner.ID == n.cfg.DeviceID {
		o.Printer = printer
		err = n.printLocal(id, o, data)
	} else {
		if len(data) > 20<<20 && n.lanAddr(owner.ID) == "" {
			err = errors.New("ไฟล์ใหญ่เกิน 20 MB (ผ่านอินเทอร์เน็ต)")
		} else {
			_, _, err = n.request(owner.ID, owner.BoxPub, Msg{Kind: "print", Group: gid, Printer: printer, Opts: o}, data, 10*time.Minute)
		}
	}
	n.addJob(JobRec{ID: id, Group: gid, Peer: owner.Name, What: "พิมพ์ → " + printer, File: file, State: stateOf(err), Msg: errText(err), TS: time.Now().Unix()})
	return err
}


func (n *Node) PrintDefaults(gid, printer string) PrintOpts {
	n.mu.Lock()
	defer n.mu.Unlock()
	o, ok := n.cfg.PrintDef[gid+"|"+printer]
	if !ok {
		o = PrintOpts{Copies: 1, Color: true}
	}
	return o
}

func (n *Node) SetPrintDefaults(gid, printer string, o PrintOpts) {
	n.mu.Lock()
	if o.Copies < 1 {
		o.Copies = 1
	}
	n.cfg.PrintDef[gid+"|"+printer] = o
	n.saveLocked()
	n.mu.Unlock()
}
