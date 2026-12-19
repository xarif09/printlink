package main

// Shared folders: the owner serves list/get/put/delete/mkdir/rename inside the folders
// it shares with a group; members call them like a network drive.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type FileEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

// resolve maps a shared folder + relative path to a local path, refusing anything outside the share.
func (n *Node) resolve(gid, folder, rel string) (string, error) {
	n.mu.Lock()
	root := n.cfg.Folders[gid][folder]
	n.mu.Unlock()
	if root == "" {
		return "", errors.New("ไม่พบโฟลเดอร์ที่แชร์")
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	clean := filepath.Clean("/" + rel)
	if strings.Contains(clean, "..") {
		return "", errors.New("ที่อยู่ไม่ถูกต้อง")
	}
	p := filepath.Join(root, filepath.FromSlash(clean))
	r, err := filepath.Rel(root, p)
	if err != nil || strings.HasPrefix(r, "..") {
		return "", errors.New("ที่อยู่ไม่ถูกต้อง")
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		rr, _ := filepath.EvalSymlinks(root)
		if rr != "" {
			if r2, err := filepath.Rel(rr, real); err != nil || strings.HasPrefix(r2, "..") {
				return "", errors.New("ที่อยู่ไม่ถูกต้อง")
			}
		}
	}
	return p, nil
}

func validName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `\/:*?"<>|`) && len([]rune(s)) <= 200
}

func (n *Node) serveFS(m Msg, payload []byte, s *Member, doc *GroupDoc) (Msg, []byte) {
	p := s.Perm
	known := false
	for _, f := range doc.Folders {
		if f.ID == m.Folder {
			known = true
		}
	}
	if !known {
		return Msg{Err: "ไม่พบโฟลเดอร์ที่แชร์"}, nil
	}
	path, err := n.resolve(m.Group, m.Folder, m.Path)
	if err != nil {
		return Msg{Err: err.Error()}, nil
	}
	fail := func(e error) (Msg, []byte) { return Msg{Err: friendly(e)}, nil }
	switch m.Op {
	case "list":
		if !p.Browse {
			return Msg{Err: "ไม่มีสิทธิ์เปิดดูไฟล์"}, nil
		}
		des, err := os.ReadDir(path)
		if err != nil {
			return fail(err)
		}
		var out []FileEntry
		for _, d := range des {
			if strings.HasSuffix(d.Name(), ".plpart") {
				continue
			}
			info, err := d.Info()
			if err != nil {
				continue
			}
			e := FileEntry{Name: d.Name(), Dir: d.IsDir(), MTime: info.ModTime().Unix()}
			if !e.Dir {
				e.Size = info.Size()
			}
			out = append(out, e)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Dir != out[j].Dir {
				return out[i].Dir
			}
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
		j, _ := json.Marshal(out)
		return Msg{Data: j}, nil
	case "get":
		if !p.Download {
			return Msg{Err: "ไม่มีสิทธิ์ดาวน์โหลด"}, nil
		}
		f, err := os.Open(path)
		if err != nil {
			return fail(err)
		}
		defer f.Close()
		st, _ := f.Stat()
		if st.IsDir() {
			return Msg{Err: "เป็นโฟลเดอร์"}, nil
		}
		ln := m.Len
		if ln <= 0 || ln > 32<<20 {
			ln = 8 << 20
		}
		buf := make([]byte, ln)
		k, err := f.ReadAt(buf, m.Off)
		if err != nil && err != io.EOF {
			return fail(err)
		}
		j, _ := json.Marshal(map[string]int64{"size": st.Size(), "mtime": st.ModTime().Unix()})
		return Msg{Data: j, Total: st.Size()}, buf[:k]
	case "put":
		if !p.Upload {
			return Msg{Err: "ไม่มีสิทธิ์อัปโหลด"}, nil
		}
		if !validName(filepath.Base(path)) {
			return Msg{Err: "ชื่อไฟล์ไม่ถูกต้อง"}, nil
		}
		part := path + ".plpart"
		flag := os.O_WRONLY | os.O_CREATE
		if m.Off == 0 {
			flag |= os.O_TRUNC
		}
		f, err := os.OpenFile(part, flag, 0644)
		if err != nil {
			return fail(err)
		}
		_, err = f.WriteAt(payload, m.Off)
		f.Close()
		if err != nil {
			return fail(err)
		}
		if m.Final {
			dst := uniquePath(path)
			if err := os.Rename(part, dst); err != nil {
				return fail(err)
			}
			n.addJob(JobRec{ID: m.ID, Group: m.Group, Peer: s.Name, What: "รับไฟล์อัปโหลด", File: filepath.Base(dst), State: "done", TS: time.Now().Unix()})
			j, _ := json.Marshal(map[string]string{"name": filepath.Base(dst)})
			return Msg{Data: j}, nil
		}
		return Msg{}, nil
	case "del":
		if !p.Delete {
			return Msg{Err: "ไม่มีสิทธิ์ลบ"}, nil
		}
		if strings.Trim(m.Path, "/\\") == "" {
			return Msg{Err: "ลบโฟลเดอร์หลักที่แชร์ไม่ได้"}, nil
		}
		if err := os.RemoveAll(path); err != nil {
			return fail(err)
		}
		return Msg{}, nil
	case "mkdir":
		if !p.Upload {
			return Msg{Err: "ไม่มีสิทธิ์สร้างโฟลเดอร์"}, nil
		}
		if !validName(filepath.Base(path)) {
			return Msg{Err: "ชื่อโฟลเดอร์ไม่ถูกต้อง"}, nil
		}
		if err := os.Mkdir(path, 0755); err != nil {
			return fail(err)
		}
		return Msg{}, nil
	case "rename":
		if !p.Upload || !p.Delete {
			return Msg{Err: "ไม่มีสิทธิ์เปลี่ยนชื่อ"}, nil
		}
		if !validName(m.To) || strings.Trim(m.Path, "/\\") == "" {
			return Msg{Err: "ชื่อใหม่ไม่ถูกต้อง"}, nil
		}
		dst := filepath.Join(filepath.Dir(path), m.To)
		if _, err := os.Stat(dst); err == nil {
			return Msg{Err: "มีชื่อนี้อยู่แล้ว"}, nil
		}
		if err := os.Rename(path, dst); err != nil {
			return fail(err)
		}
		return Msg{}, nil
	}
	return Msg{Err: "ไม่รู้จักคำสั่ง"}, nil
}

func friendly(err error) string {
	switch {
	case os.IsNotExist(err):
		return "ไม่พบไฟล์หรือโฟลเดอร์"
	case os.IsExist(err):
		return "มีชื่อนี้อยู่แล้ว"
	case os.IsPermission(err):
		return "Windows ไม่อนุญาตให้เข้าถึง"
	}
	return err.Error()
}

func uniquePath(p string) string {
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		q := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(q); os.IsNotExist(err) {
			return q
		}
	}
}

// ---------- client side ----------

// fsCall runs one file operation against the group owner (directly when we are the owner).
func (n *Node) fsCall(gid string, m Msg, payload []byte) (Msg, []byte, error) {
	owner, doc, err := n.ownerOf(gid)
	if err != nil {
		return Msg{}, nil, err
	}
	m.Kind, m.Group = "fs", gid
	if owner.ID == n.cfg.DeviceID {
		me := *owner
		m.ID = newMsgID()
		r, rp := n.serveFS(m, payload, &me, doc)
		if r.Err != "" {
			return r, rp, errors.New(r.Err)
		}
		return r, rp, nil
	}
	return n.request(owner.ID, owner.BoxPub, m, payload, 5*time.Minute)
}

func (n *Node) FSList(gid, folder, path string) ([]FileEntry, error) {
	r, _, err := n.fsCall(gid, Msg{Op: "list", Folder: folder, Path: path}, nil)
	if err != nil {
		return nil, err
	}
	var out []FileEntry
	json.Unmarshal(r.Data, &out)
	if out == nil {
		out = []FileEntry{}
	}
	return out, nil
}

func (n *Node) FSSimple(gid, op, folder, path, to string) error {
	_, _, err := n.fsCall(gid, Msg{Op: op, Folder: folder, Path: path, To: to}, nil)
	return err
}

// ---------- transfers with progress ----------

type Transfer struct {
	ID    string `json:"id"`
	Up    bool   `json:"up"`
	Name  string `json:"name"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
	State string `json:"state"` // working, done, error
	Msg   string `json:"msg"`
	Local string `json:"local"`
	TS    int64  `json:"ts"`
}

var (
	trMu      sync.Mutex
	transfers []*Transfer
)

func newTransfer(up bool, name, local string) *Transfer {
	t := &Transfer{ID: randID(8), Up: up, Name: name, Local: local, State: "working", TS: time.Now().Unix()}
	trMu.Lock()
	transfers = append([]*Transfer{t}, transfers...)
	if len(transfers) > 50 {
		transfers = transfers[:50]
	}
	trMu.Unlock()
	return t
}

func (t *Transfer) set(done, total int64, state, msg string) {
	trMu.Lock()
	t.Done, t.Total, t.State, t.Msg = done, total, state, msg
	trMu.Unlock()
}

func listTransfers() []Transfer {
	trMu.Lock()
	defer trMu.Unlock()
	out := []Transfer{}
	for _, t := range transfers {
		out = append(out, *t)
	}
	return out
}

func (n *Node) chunkFor(gid string) (int64, bool) {
	owner, _, err := n.ownerOf(gid)
	if err == nil && (owner.ID == n.cfg.DeviceID || n.lanAddr(owner.ID) != "" && os.Getenv("PRINTLINK_NOLAN") == "") {
		return 16 << 20, true
	}
	return 6 << 20, false
}

const internetMax = 200 << 20

// Download copies a remote file into destDir. Runs in the background; progress via transfers.
func (n *Node) Download(gid, folder, path, destDir string) (*Transfer, error) {
	name := filepath.Base(filepath.FromSlash(path))
	if !validName(name) {
		return nil, errors.New("ชื่อไฟล์ไม่ถูกต้อง")
	}
	if st, err := os.Stat(destDir); err != nil || !st.IsDir() {
		return nil, errors.New("ไม่พบโฟลเดอร์ปลายทาง")
	}
	t := newTransfer(false, name, "")
	go func() {
		chunk, lan := n.chunkFor(gid)
		dst := uniquePath(filepath.Join(destDir, name))
		part := dst + ".plpart"
		f, err := os.Create(part)
		if err != nil {
			t.set(0, 0, "error", friendly(err))
			return
		}
		var off, total int64 = 0, -1
		for total < 0 || off < total {
			r, data, err := n.fsCall(gid, Msg{Op: "get", Folder: folder, Path: path, Off: off, Len: chunk}, nil)
			if err != nil {
				f.Close()
				os.Remove(part)
				t.set(off, total, "error", err.Error())
				return
			}
			total = r.Total
			if !lan && total > internetMax {
				f.Close()
				os.Remove(part)
				t.set(0, total, "error", "ไฟล์ใหญ่เกิน 200 MB — ดาวน์โหลดได้เมื่ออยู่วงแลนเดียวกัน")
				return
			}
			if len(data) == 0 && off < total {
				f.Close()
				os.Remove(part)
				t.set(off, total, "error", "ได้ข้อมูลไม่ครบ")
				return
			}
			f.WriteAt(data, off)
			off += int64(len(data))
			t.set(off, total, "working", "")
		}
		f.Close()
		if err := os.Rename(part, dst); err != nil {
			t.set(off, total, "error", friendly(err))
			return
		}
		trMu.Lock()
		t.Local = dst
		trMu.Unlock()
		t.set(off, total, "done", "")
	}()
	return t, nil
}

// Upload sends a local file into a remote folder.
func (n *Node) Upload(gid, folder, remoteDir, local string) (*Transfer, error) {
	st, err := os.Stat(local)
	if err != nil || st.IsDir() {
		return nil, errors.New("เลือกได้เฉพาะไฟล์")
	}
	name := filepath.Base(local)
	chunk, lan := n.chunkFor(gid)
	if !lan && st.Size() > internetMax {
		return nil, errors.New("ไฟล์ใหญ่เกิน 200 MB — อัปโหลดได้เมื่ออยู่วงแลนเดียวกัน")
	}
	t := newTransfer(true, name, local)
	go func() {
		f, err := os.Open(local)
		if err != nil {
			t.set(0, 0, "error", friendly(err))
			return
		}
		defer f.Close()
		total := st.Size()
		target := strings.TrimRight(strings.ReplaceAll(remoteDir, "\\", "/"), "/") + "/" + name
		buf := make([]byte, chunk)
		var off int64
		for {
			k, rerr := f.ReadAt(buf, off)
			if rerr != nil && rerr != io.EOF {
				t.set(off, total, "error", friendly(rerr))
				return
			}
			final := off+int64(k) >= total
			if _, _, err := n.fsCall(gid, Msg{Op: "put", Folder: folder, Path: target, Off: off, Total: total, Final: final}, buf[:k]); err != nil {
				t.set(off, total, "error", err.Error())
				return
			}
			off += int64(k)
			t.set(off, total, "working", "")
			if final {
				break
			}
		}
		t.set(total, total, "done", "")
	}()
	return t, nil
}

// UploadDir copies a whole local folder (with subfolders) into remoteDir.
func (n *Node) UploadDir(gid, folder, remoteDir, local string) (*Transfer, error) {
	st, err := os.Stat(local)
	if err != nil || !st.IsDir() {
		return nil, errors.New("ไม่พบโฟลเดอร์")
	}
	base := strings.TrimRight(strings.ReplaceAll(remoteDir, "\\", "/"), "/") + "/" + filepath.Base(local)
	var files []string
	var dirs []string
	var total int64
	filepath.Walk(local, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(local, p)
		if info.IsDir() {
			dirs = append(dirs, rel)
		} else {
			files = append(files, rel)
			total += info.Size()
		}
		return nil
	})
	_, lan := n.chunkFor(gid)
	if !lan && total > internetMax {
		return nil, errors.New("โฟลเดอร์ใหญ่เกิน 200 MB — อัปโหลดได้เมื่ออยู่วงแลนเดียวกัน")
	}
	t := newTransfer(true, filepath.Base(local), local)
	go func() {
		remote := func(rel string) string {
			if rel == "." {
				return base
			}
			return base + "/" + filepath.ToSlash(rel)
		}
		for _, d := range dirs {
			if err := n.FSSimple(gid, "mkdir", folder, remote(d), ""); err != nil && !strings.Contains(err.Error(), "มีชื่อนี้อยู่แล้ว") {
				t.set(0, total, "error", err.Error())
				return
			}
		}
		var done int64
		for _, f := range files {
			sub, err := n.Upload(gid, folder, filepath.ToSlash(filepath.Dir(remote(f))), filepath.Join(local, f))
			if err != nil {
				t.set(done, total, "error", err.Error())
				return
			}
			for {
				time.Sleep(300 * time.Millisecond)
				trMu.Lock()
				st, d, m := sub.State, sub.Done, sub.Msg
				trMu.Unlock()
				t.set(done+d, total, "working", "")
				if st == "error" {
					t.set(done, total, "error", f+": "+m)
					return
				}
				if st == "done" {
					done += d
					break
				}
			}
		}
		t.set(total, total, "done", "")
	}()
	return t, nil
}

// DownloadDir copies a remote folder (with subfolders) into destDir.
func (n *Node) DownloadDir(gid, folder, path, destDir string) (*Transfer, error) {
	name := filepath.Base(filepath.FromSlash(path))
	if !validName(name) {
		return nil, errors.New("ชื่อโฟลเดอร์ไม่ถูกต้อง")
	}
	t := newTransfer(false, name, "")
	go func() {
		root := uniquePath(filepath.Join(destDir, name))
		var walk func(remote, local string) error
		var done int64
		walk = func(remote, local string) error {
			if err := os.MkdirAll(local, 0755); err != nil {
				return err
			}
			es, err := n.FSList(gid, folder, remote)
			if err != nil {
				return err
			}
			for _, e := range es {
				rp := strings.TrimRight(remote, "/") + "/" + e.Name
				if e.Dir {
					if err := walk(rp, filepath.Join(local, e.Name)); err != nil {
						return err
					}
					continue
				}
				sub, err := n.Download(gid, folder, rp, local)
				if err != nil {
					return err
				}
				for {
					time.Sleep(300 * time.Millisecond)
					trMu.Lock()
					st, d, m := sub.State, sub.Done, sub.Msg
					trMu.Unlock()
					t.set(done+d, 0, "working", "")
					if st == "error" {
						return errors.New(e.Name + ": " + m)
					}
					if st == "done" {
						done += d
						break
					}
				}
			}
			return nil
		}
		if err := walk(path, root); err != nil {
			t.set(done, 0, "error", err.Error())
			return
		}
		trMu.Lock()
		t.Local = root
		trMu.Unlock()
		t.set(done, done, "done", "")
	}()
	return t, nil
}
