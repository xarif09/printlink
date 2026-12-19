package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// A ready-to-use copy of PrintLink carries the shared GitHub settings at the end of the .exe,
// so people who install it never deal with GitHub or tokens.
var trailerMagic = []byte("PLKEY1\x00\x00")

func splitExe(data []byte) ([]byte, *Central) {
	if len(data) < 12 || !bytes.HasSuffix(data, trailerMagic) {
		return data, nil
	}
	n := int(binary.BigEndian.Uint32(data[len(data)-12 : len(data)-8]))
	if n <= 0 || n > len(data)-12 {
		return data, nil
	}
	js := data[len(data)-12-n : len(data)-12]
	var c Central
	if json.Unmarshal(js, &c) != nil || c.Repo == "" {
		return data, nil
	}
	return data[:len(data)-12-n], &c
}

func embeddedCentral() *Central {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return nil
	}
	_, c := splitExe(data)
	return c
}

// exportReady writes PrintLink-Setup.exe (with the shared settings inside) next to this program.
func exportReady(c *Central) (string, error) {
	if c == nil {
		return "", errors.New("ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์กลาง")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	base, _ := splitExe(data)
	if !strings.HasPrefix(c.Repo, "https://") {
		return "", errors.New("ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์กลาง")
	}
	js, _ := json.Marshal(Central{Repo: c.Repo}) // address only — no key inside
	out := append(append([]byte{}, base...), js...)
	l := make([]byte, 4)
	binary.BigEndian.PutUint32(l, uint32(len(js)))
	out = append(append(out, l...), trailerMagic...)
	p := filepath.Join(filepath.Dir(exe), "PrintLink-Setup.exe")
	if err := os.WriteFile(p, out, 0755); err != nil {
		return "", err
	}
	return p, nil
}
