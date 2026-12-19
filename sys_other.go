//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func hiddenCmd(name string, args ...string) *exec.Cmd { return exec.Command(name, args...) }

func registerSystem() {}

func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		exec.Command("open", url).Start()
	} else {
		exec.Command("xdg-open", url).Start()
	}
}


func openApp(url string) { openBrowser(url) }

func selfInstall(args []string) bool { return false }
