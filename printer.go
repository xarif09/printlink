package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type Printer struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type PrintOpts struct {
	Printer string `json:"printer"`
	Copies  int    `json:"copies"`
	Color   bool   `json:"color"`
	Duplex  bool   `json:"duplex"`
	File    string `json:"file"` // original file name
}

func listPrinters() ([]Printer, error) {
	if runtime.GOOS == "windows" {
		out, err := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command",
			"[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-Printer | Select-Object Name,@{n='S';e={[string]$_.PrinterStatus}} | ConvertTo-Json -Compress").Output()
		if err != nil {
			return nil, err
		}
		s := strings.TrimSpace(string(out))
		if s == "" {
			return nil, nil
		}
		if !strings.HasPrefix(s, "[") {
			s = "[" + s + "]"
		}
		var raw []struct{ Name, S string }
		if err := json.Unmarshal([]byte(s), &raw); err != nil {
			return nil, err
		}
		var ps []Printer
		for _, r := range raw {
			// skip virtual printers that make no sense to share
			st := "พร้อม"
			if r.S != "Normal" && r.S != "0" && r.S != "" {
				st = r.S
			}
			ps = append(ps, Printer{Name: r.Name, Status: st})
		}
		return ps, nil
	}
	out, err := exec.Command("lpstat", "-e").Output()
	if err != nil {
		return nil, err
	}
	var ps []Printer
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			ps = append(ps, Printer{Name: l, Status: "พร้อม"})
		}
	}
	return ps, nil
}

var sumatraMu sync.Mutex

var sumatraURLs = []string{
	"https://www.sumatrapdfreader.org/dl/rel/3.5.2/SumatraPDF-3.5.2-64.exe",
	"https://files2.sumatrapdfreader.org/software/sumatrapdf/rel/3.5.2/SumatraPDF-3.5.2-64.exe",
}

// ensureSumatra downloads the portable PDF printer engine once (Windows only).
func ensureSumatra() (string, error) {
	sumatraMu.Lock()
	defer sumatraMu.Unlock()
	p := filepath.Join(dataDir(), "SumatraPDF.exe")
	cands := []string{p}
	if exe, err := os.Executable(); err == nil { // a copy placed next to PrintLink.exe also works
		cands = append(cands, filepath.Join(filepath.Dir(exe), "SumatraPDF.exe"))
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if v := os.Getenv(env); v != "" {
			cands = append(cands, filepath.Join(v, "SumatraPDF", "SumatraPDF.exe"))
		}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.Size() > 1_000_000 {
			return c, nil
		}
	}
	logf("กำลังติดตั้งตัวพิมพ์ PDF (SumatraPDF) ครั้งแรก...")
	var resp *http.Response
	var err error
	for _, u := range sumatraURLs {
		resp, err = http.Get(u)
		if err == nil && resp.StatusCode == 200 {
			break
		}
		if resp != nil {
			resp.Body.Close()
		}
		resp = nil
	}
	if resp == nil {
		return "", fmt.Errorf("ดาวน์โหลดตัวพิมพ์ PDF ไม่ได้ (เน็ตอาจถูกบล็อก) — วางไฟล์ SumatraPDF.exe ไว้ข้าง PrintLink.exe แทนได้")
	}
	defer resp.Body.Close()
	tmp := p + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

func printFile(path string, o PrintOpts) error {
	if o.Copies < 1 {
		o.Copies = 1
	}
	if o.Copies > 50 {
		return errors.New("จำนวนชุดเกิน 50")
	}
	if runtime.GOOS == "windows" {
		exe, err := ensureSumatra()
		if err != nil {
			// fallback: ask Windows' default app for this file type to print it
			ps := "Start-Process -FilePath '" + strings.ReplaceAll(path, "'", "''") + "' -Verb PrintTo -ArgumentList '\"" + strings.ReplaceAll(o.Printer, "'", "''") + "\"' -Wait"
			if e2 := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Run(); e2 == nil {
				logf("พิมพ์ด้วยโปรแกรมเริ่มต้นของ Windows แทน (ตั้งค่าสี/สองหน้าไม่ได้)")
				return nil
			}
			return err
		}
		set := []string{fmt.Sprintf("%dx", o.Copies)}
		if o.Duplex {
			set = append(set, "duplexlong")
		} else {
			set = append(set, "simplex")
		}
		if o.Color {
			set = append(set, "color")
		} else {
			set = append(set, "monochrome")
		}
		out, err := hiddenCmd(exe, "-print-to", o.Printer, "-print-settings", strings.Join(set, ","), "-silent", "-exit-when-done", path).CombinedOutput()
		if err != nil {
			return fmt.Errorf("สั่งพิมพ์ไม่สำเร็จ: %v %s", err, trim(string(out), 200))
		}
		return nil
	}
	args := []string{"-d", o.Printer, "-n", fmt.Sprint(o.Copies)}
	if o.Duplex {
		args = append(args, "-o", "sides=two-sided-long-edge")
	}
	if !o.Color {
		args = append(args, "-o", "print-color-mode=monochrome")
	}
	out, err := exec.Command("lp", append(args, path)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("สั่งพิมพ์ไม่สำเร็จ: %v %s", err, string(out))
	}
	return nil
}
