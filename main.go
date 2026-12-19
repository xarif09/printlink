package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const version = "2.0.0"

var ports = []string{"8631", "8632", "8633", "8634", "8635"}

func main() {
	background := false
	joinCode := ""
	for _, a := range os.Args[1:] {
		if a == "--background" {
			background = true
		} else if strings.HasPrefix(strings.ToLower(a), "printlink://") {
			joinCode = a[strings.LastIndex(a, "/")+1:]
		}
	}
	if p := os.Getenv("PRINTLINK_PORT"); p != "" { // second copy on one PC (testing)
		ports = []string{p}
	}
	ln, base, running := listen()
	if running {
		if joinCode != "" {
			r, _ := http.NewRequest("POST", base+"/api/group/join", strings.NewReader(`{"code":`+strconv.Quote(joinCode)+`}`))
			r.Header.Set("X-PrintLink", "1")
			http.DefaultClient.Do(r)
		}
		if !background {
			openUI(base)
		}
		return
	}
	if ln != nil {
		ln.Close()
	}
	if os.Getenv("PRINTLINK_PORT") == "" && selfInstall(os.Args[1:]) {
		return
	}
	ln, base, _ = listen()
	if ln == nil {
		return
	}
	if lf, err := os.OpenFile(filepath.Join(dataDir(), "printlink.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600); err == nil {
		os.Stdout = lf
	}
	node = loadNode()
	if os.Getenv("PRINTLINK_PORT") == "" {
		registerSystem()
	}
	logf("PrintLink %s เริ่มทำงาน (เครื่อง %s)", version, node.cfg.Name)
	go node.Run()
	go virtualPrinterLoop()
	if joinCode != "" {
		go func() {
			if err := node.Join(joinCode); err != nil {
				logf("เข้ากลุ่มไม่สำเร็จ: %v", err)
			}
		}()
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		if background {
			startTray(base)
		} else {
			openUI(base)
		}
	}()
	http.Serve(ln, guard(routes()))
}

// listen picks a free port; if PrintLink already runs on one, it reports that instead.
func listen() (net.Listener, string, bool) {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	for _, p := range ports {
		base := "http://127.0.0.1:" + p
		if ln, err := net.Listen("tcp", "127.0.0.1:"+p); err == nil {
			return ln, base, false
		}
		if r, err := c.Get(base + "/api/ping"); err == nil {
			ok := r.Header.Get("X-PrintLink") == "1"
			r.Body.Close()
			if ok {
				return nil, base, true
			}
		}
	}
	return nil, "", false
}

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	w.WriteHeader(400)
	jsonOut(w, map[string]string{"error": err.Error()})
}

// guard blocks other websites from driving the local API.
func guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.URL.Path != "/api/ping" && r.Header.Get("X-PrintLink") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		w.Header().Set("X-PrintLink", "1")
		h.ServeHTTP(w, r)
	})
}

type args map[string]any

func (a args) s(k string) string { v, _ := a[k].(string); return v }
func (a args) b(k string) bool   { v, _ := a[k].(bool); return v }

func routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("PrintLink")) })
	mux.HandleFunc("/api/state", apiState)
	h := func(path string, f func(args) (any, error)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			var in args
			json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in)
			if in == nil {
				in = args{}
			}
			out, err := f(in)
			if err != nil {
				fail(w, err)
				return
			}
			if out == nil {
				out = map[string]bool{"ok": true}
			}
			jsonOut(w, out)
		})
	}
	h("/api/group/create", func(a args) (any, error) {
		gid, err := node.CreateGroup(a.s("name"))
		return map[string]string{"id": gid, "code": formatCode(gid)}, err
	})
	h("/api/group/rename", func(a args) (any, error) { return nil, node.RenameGroup(a.s("group"), a.s("name")) })
	h("/api/group/delete", func(a args) (any, error) { return nil, node.DeleteGroup(a.s("group")) })
	h("/api/group/join", func(a args) (any, error) { return nil, node.Join(a.s("code")) })
	h("/api/group/leave", func(a args) (any, error) { return nil, node.Leave(a.s("group")) })
	h("/api/group/approve", func(a args) (any, error) { return nil, node.Approve(a.s("group"), a.s("id"), a.b("ok")) })
	h("/api/group/remove", func(a args) (any, error) { return nil, node.RemoveMember(a.s("group"), a.s("id")) })
	h("/api/group/perm", func(a args) (any, error) {
		var p Perm
		b, _ := json.Marshal(a["perm"])
		json.Unmarshal(b, &p)
		return nil, node.SetPerm(a.s("group"), a.s("id"), p)
	})
	h("/api/group/printers", func(a args) (any, error) {
		var names []string
		b, _ := json.Marshal(a["printers"])
		json.Unmarshal(b, &names)
		return nil, node.SetPrinters(a.s("group"), names)
	})
	h("/api/group/folders", func(a args) (any, error) {
		var fs []FolderShare
		b, _ := json.Marshal(a["folders"])
		json.Unmarshal(b, &fs)
		return nil, node.SetFolders(a.s("group"), fs)
	})
	h("/api/rename", func(a args) (any, error) {
		name := strings.TrimSpace(a.s("name"))
		if name == "" || len([]rune(name)) > 40 {
			return nil, fmt.Errorf("ชื่อเครื่องต้องยาว 1–40 ตัวอักษร")
		}
		node.mu.Lock()
		node.cfg.Name = name
		node.lastPub = time.Time{}
		node.saveLocked()
		node.mu.Unlock()
		node.poke()
		return nil, nil
	})
	// print a local file (used by the app and by the virtual printers)
	h("/api/print", func(a args) (any, error) {
		data, err := os.ReadFile(a.s("file"))
		if err != nil {
			return nil, fmt.Errorf("อ่านไฟล์ไม่ได้")
		}
		cp, _ := a["copies"].(float64)
		o := PrintOpts{Copies: int(cp), Color: a.b("color"), Duplex: a.b("duplex")}
		name := a.s("name")
		if name == "" {
			name = filepath.Base(a.s("file"))
		}
		go node.Print(a.s("group"), a.s("printer"), o, name, data)
		return nil, nil
	})
	h("/api/fs/list", func(a args) (any, error) { return node.FSList(a.s("group"), a.s("folder"), a.s("path")) })
	h("/api/fs/op", func(a args) (any, error) {
		op := a.s("op")
		if op != "del" && op != "mkdir" && op != "rename" {
			return nil, fmt.Errorf("ไม่รู้จักคำสั่ง")
		}
		return nil, node.FSSimple(a.s("group"), op, a.s("folder"), a.s("path"), a.s("to"))
	})
	h("/api/fs/download", func(a args) (any, error) {
		if a.b("dir") {
			return node.DownloadDir(a.s("group"), a.s("folder"), a.s("path"), a.s("dest"))
		}
		return node.Download(a.s("group"), a.s("folder"), a.s("path"), a.s("dest"))
	})
	h("/api/fs/upload", func(a args) (any, error) {
		if st, err := os.Stat(a.s("local")); err == nil && st.IsDir() {
			return node.UploadDir(a.s("group"), a.s("folder"), a.s("path"), a.s("local"))
		}
		return node.Upload(a.s("group"), a.s("folder"), a.s("path"), a.s("local"))
	})
	h("/api/print/defaults", func(a args) (any, error) {
		if _, ok := a["duplex"]; ok {
			node.SetPrintDefaults(a.s("group"), a.s("printer"), PrintOpts{Copies: 1, Color: a.b("color"), Duplex: a.b("duplex")})
		}
		return node.PrintDefaults(a.s("group"), a.s("printer")), nil
	})
	h("/api/vprint/apply", func(a args) (any, error) { vprintApply(); return nil, nil })
	h("/api/export", func(a args) (any, error) {
		p, err := exportReady(&Central{Repo: node.cfg.Vault})
		return map[string]string{"path": p}, err
	})
	h("/api/vault", func(a args) (any, error) { // admin: point at a vault
		u := strings.TrimSpace(a.s("url"))
		if !strings.HasPrefix(u, "https://script.google.com/") {
			return nil, fmt.Errorf("ที่อยู่ไม่ถูกต้อง")
		}
		node.mu.Lock()
		node.cfg.Vault = u
		node.vault = &GH{Repo: u}
		node.saveLocked()
		node.mu.Unlock()
		return nil, nil
	})
	return mux
}

type memberView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	Perm   Perm   `json:"perm"`
	Online bool   `json:"online"`
	Me     bool   `json:"me"`
	LAN    bool   `json:"lan"`
}

type printerView struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type folderView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"` // owner only
}

type groupView struct {
	ID       string        `json:"id"`
	Code     string        `json:"code"`
	Name     string        `json:"name"`
	Owner    bool          `json:"owner"`
	Pending  bool          `json:"pending"`
	OwnerID  string        `json:"owner_id"`
	OwnerNm  string        `json:"owner_name"`
	Online   bool          `json:"online"`
	MyPerm   Perm          `json:"my_perm"`
	Members  []memberView  `json:"members"`
	Printers []printerView `json:"printers"`
	Folders  []folderView  `json:"folders"`
	Requests []JoinReq     `json:"requests"`
}

func apiState(w http.ResponseWriter, r *http.Request) {
	n := node
	n.mu.Lock()
	defer n.mu.Unlock()
	gs := []groupView{}
	for _, g := range n.cfg.Groups {
		v := groupView{ID: g.ID, Code: formatCode(g.ID), Name: g.Name, Owner: g.OwnerSign == n.cfg.Keys.SignPub(), Pending: g.Pending,
			Members: []memberView{}, Printers: []printerView{}, Folders: []folderView{}, Requests: []JoinReq{}}
		if d := n.groups[g.ID]; d != nil {
			v.OwnerID = d.Owner
			if o := memberOf(d, d.Owner); o != nil {
				v.OwnerNm = o.Name
			}
			v.Online = n.online(d.Owner)
			if me := memberOf(d, n.cfg.DeviceID); me != nil {
				v.MyPerm = me.Perm
			}
			for _, m := range d.Members {
				_, lan := n.lanOK[m.ID]
				v.Members = append(v.Members, memberView{ID: m.ID, Name: m.Name, Role: m.Role, Perm: m.Perm, Online: n.online(m.ID), Me: m.ID == n.cfg.DeviceID, LAN: lan && n.lanOK[m.ID].addr != ""})
			}
			status := map[string]string{}
			for _, p := range n.devices[d.Owner].Printers {
				status[p.Name] = p.Status
			}
			if v.Owner {
				for _, p := range n.myPrint {
					status[p.Name] = p.Status
				}
			}
			for _, p := range d.Printers {
				st := status[p]
				if st == "" {
					st = "ไม่ทราบ"
				}
				v.Printers = append(v.Printers, printerView{Name: p, Status: st})
			}
			for _, f := range d.Folders {
				fv := folderView{ID: f.ID, Name: f.Name}
				if v.Owner {
					fv.Path = n.cfg.Folders[g.ID][f.ID]
				}
				v.Folders = append(v.Folders, fv)
			}
		}
		if v.Owner {
			v.Requests = append(v.Requests, n.cfg.Requests[g.ID]...)
		}
		gs = append(gs, v)
	}
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].Owner && !gs[j].Owner })
	myp := []printerView{}
	for _, p := range n.myPrint {
		myp = append(myp, printerView{p.Name, p.Status})
	}
	jsonOut(w, map[string]any{
		"version": version, "device": map[string]string{"id": n.cfg.DeviceID, "name": n.cfg.Name},
		"ready": strings.HasPrefix(n.cfg.Vault, "https://"), "problem": ghProblem.Load(),
		"groups": gs, "my_printers": myp, "jobs": n.cfg.Jobs, "transfers": listTransfers(),
		"logs": n.logs, "lan": n.lanAddrs, "vprinters": vprintersView(), "vprint_error": vprintError(),
	})
}
