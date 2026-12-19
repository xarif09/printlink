package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// GH talks to the PrintLink vault (a Google Apps Script web app). The vault holds the
// GitHub key and relays to the data repo, so no key is ever stored in this program.
// Repo = vault URL. Prefix = folder of this group, e.g. "groups/abcd2345/".
type GH struct {
	Repo   string
	Token  string // unused (kept for old configs)
	Prefix string
}

var ErrNotFound = errors.New("not found")

var ghProblem atomic.Value // string shown in the UI
var rateLimitedUntil atomic.Int64

func init() { ghProblem.Store("") }

type ghEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Sha  string `json:"sha"`
	Size int    `json:"size"`
}

var httpc = &http.Client{Timeout: 180 * time.Second}

type vaultResp struct {
	OK      bool      `json:"ok"`
	Ready   bool      `json:"ready"`
	Code    int       `json:"code"`
	Error   string    `json:"error"`
	Sha     string    `json:"sha"`
	Content string    `json:"content"`
	Entries []ghEntry `json:"entries"`
}

func (g *GH) call(req map[string]any) (*vaultResp, error) {
	if !strings.HasPrefix(g.Repo, "https://") {
		return nil, errors.New("ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์กลาง")
	}
	body, _ := json.Marshal(req)
	resp, err := httpc.Post(g.Repo, "application/json", bytes.NewReader(body))
	if err != nil {
		ghProblem.Store("เชื่อมต่ออินเทอร์เน็ตไม่ได้ — จะลองใหม่อัตโนมัติ")
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		ghProblem.Store("ระบบกลางมีผู้ใช้หนาแน่น — จะลองใหม่อัตโนมัติ")
		rateLimitedUntil.Store(time.Now().Add(time.Minute).Unix())
		return nil, fmt.Errorf("ระบบกลางไม่ว่าง (%d)", resp.StatusCode)
	}
	var v vaultResp
	if err := json.Unmarshal(data, &v); err != nil {
		ghProblem.Store("ระบบกลางตอบกลับผิดรูปแบบ — จะลองใหม่อัตโนมัติ")
		return nil, errors.New("ระบบกลางตอบกลับผิดรูปแบบ")
	}
	ghProblem.Store("")
	if v.Code == 404 {
		return &v, ErrNotFound
	}
	if v.Code != 0 {
		if v.Code == 401 || v.Code == 403 {
			ghProblem.Store("ระบบกลางปฏิเสธการเชื่อมต่อ — ติดต่อผู้ดูแลระบบ")
		}
		return &v, fmt.Errorf("ระบบกลาง %d: %s", v.Code, trim(v.Error, 150))
	}
	return &v, nil
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (g *GH) Get(path string) ([]byte, string, error) {
	v, err := g.call(map[string]any{"op": "get", "path": g.Prefix + path})
	if err != nil {
		return nil, "", err
	}
	d, err := b64.DecodeString(v.Content)
	return d, v.Sha, err
}

func (g *GH) GetRaw(path string) ([]byte, error) {
	d, _, err := g.Get(path)
	return d, err
}

func (g *GH) List(dir string) ([]ghEntry, error) {
	v, err := g.call(map[string]any{"op": "list", "path": g.Prefix + dir})
	if err == ErrNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for i := range v.Entries {
		v.Entries[i].Path = strings.TrimPrefix(v.Entries[i].Path, g.Prefix)
	}
	return v.Entries, nil
}

func (g *GH) Put(path string, content []byte, sha, msg string) error {
	for try := 0; try < 4; try++ {
		req := map[string]any{"op": "put", "path": g.Prefix + path, "content": b64.EncodeToString(content)}
		if sha != "" {
			req["sha"] = sha
		}
		v, err := g.call(req)
		if err == nil {
			return nil
		}
		if v != nil && (v.Code == 409 || v.Code == 422) {
			time.Sleep(time.Duration(500*(try+1)) * time.Millisecond)
			if _, s, e2 := g.Get(path); e2 == nil {
				sha = s
			} else if e2 == ErrNotFound {
				sha = ""
			}
			continue
		}
		return err
	}
	return errors.New("เขียนข้อมูลไม่สำเร็จ (ชนกัน)")
}

func (g *GH) Delete(path, sha, msg string) error {
	for try := 0; try < 4; try++ {
		v, err := g.call(map[string]any{"op": "del", "path": g.Prefix + path, "sha": sha})
		if err == nil || err == ErrNotFound {
			return nil
		}
		if v != nil && (v.Code == 409 || v.Code == 422) {
			time.Sleep(time.Duration(500*(try+1)) * time.Millisecond)
			_, s, e2 := g.Get(path)
			if e2 == ErrNotFound {
				return nil
			}
			sha = s
			continue
		}
		return err
	}
	return errors.New("ลบข้อมูลไม่สำเร็จ")
}

// Ping reports whether the vault answers and already holds its key.
func (g *GH) Ping() (bool, error) {
	v, err := g.call(map[string]any{"op": "ping"})
	if err != nil {
		return false, err
	}
	return v.Ready, nil
}

// SetKey hands the data-repo key to a fresh vault (admin, once).
func (g *GH) SetKey(repo, token string) error {
	_, err := g.call(map[string]any{"op": "setkey", "repo": repo, "token": token})
	return err
}
