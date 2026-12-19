//go:build windows

package main

import (
	"strings"
	"io"
	"os"
	"path/filepath"
	"os/exec"
	"syscall"
)

func hiddenCmd(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return c
}

// registerSystem: printlink:// links open this program, and it starts with Windows.
func registerSystem() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	q := `"` + exe + `"`
	cmds := [][]string{
		{"add", `HKCU\Software\Classes\printlink`, "/ve", "/d", "URL:PrintLink", "/f"},
		{"add", `HKCU\Software\Classes\printlink`, "/v", "URL Protocol", "/d", "", "/f"},
		{"add", `HKCU\Software\Classes\printlink\shell\open\command`, "/ve", "/d", q + ` "%1"`, "/f"},
		{"add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "PrintLink", "/d", q + " --background", "/f"},
	}
	for _, c := range cmds {
		hiddenCmd("reg", c...).Run()
	}
	makeShortcuts()
}

func openBrowser(url string) {
	hiddenCmd("rundll32", "url.dll,FileProtocolHandler", url).Start()
}


// openApp shows the PrintLink window: Edge (built into Windows 10/11) in app mode —
// no address bar or tabs, its own window and taskbar icon.
func openApp(url string) {
	prof := filepath.Join(dataDir(), "window")
	args := []string{"--app=" + url, "--user-data-dir=" + prof, "--window-size=1000,780", "--no-first-run", "--no-default-browser-check"}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
			exe := filepath.Join(os.Getenv(env), rel)
			if _, err := os.Stat(exe); err == nil {
				if hiddenCmd(exe, args...).Start() == nil {
					return
				}
			}
		}
	}
	openBrowser(url)
}

func installDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "PrintLink")
}

// selfInstall copies this program to its install folder (once, or when updated) and
// runs it from there, so it does not depend on where the download was saved.
// Returns true when the installed copy was started and this one should exit.
func selfInstall(args []string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	dst := filepath.Join(installDir(), "PrintLink.exe")
	if strings.EqualFold(filepath.Clean(exe), filepath.Clean(dst)) {
		return false
	}
	src, err := os.Stat(exe)
	if err != nil {
		return false
	}
	if cur, err := os.Stat(dst); err != nil || cur.Size() != src.Size() || cur.ModTime().Before(src.ModTime()) {
		os.MkdirAll(installDir(), 0755)
		in, err := os.Open(exe)
		if err != nil {
			return false
		}
		out, err := os.Create(dst + ".new")
		if err != nil {
			in.Close()
			return false
		}
		_, err = io.Copy(out, in)
		in.Close()
		out.Close()
		if err != nil || os.Rename(dst+".new", dst) != nil {
			os.Remove(dst + ".new")
			return false
		}
	}
	return hiddenCmd(dst, args...).Start() == nil
}

func makeShortcuts() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	ps := `$w=New-Object -ComObject WScript.Shell; foreach($p in @([Environment]::GetFolderPath('Desktop'),[Environment]::GetFolderPath('Programs'))){ $l=$w.CreateShortcut((Join-Path $p 'PrintLink.lnk')); $l.TargetPath='` + strings.ReplaceAll(exe, "'", "''") + `'; $l.WorkingDirectory='` + strings.ReplaceAll(filepath.Dir(exe), "'", "''") + `'; $l.Description='PrintLink - แชร์เครื่องพิมพ์และไฟล์'; $l.Save() }`
	hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
}
