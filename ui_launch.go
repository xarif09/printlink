package main

import (
	"bytes"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
)

// The Windows app window (C# WinForms) ships inside this program and is written next to it.
//
//go:embed PrintLinkUI.exe
var uiExe []byte

func uiPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	p := filepath.Join(filepath.Dir(exe), "PrintLinkUI.exe")
	if cur, err := os.ReadFile(p); err != nil || !bytes.Equal(cur, uiExe) {
		os.WriteFile(p+".new", uiExe, 0755)
		if os.Rename(p+".new", p) != nil { // running copy: try again next time
			os.Remove(p + ".new")
		}
	}
	return p
}

// openUI shows the app window; startTray starts it hidden with its icon by the clock.
func openUI(base string) { launchUI(base, false) }
func startTray(base string) { launchUI(base, true) }

func launchUI(base string, tray bool) {
	p := uiPath()
	if p == "" {
		return
	}
	args := []string{base}
	if tray {
		args = append(args, "--tray")
	}
	exec.Command(p, args...).Start()
}
