package main

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
)

// Virtual printers: every printer shared with this device (as a member) gets a local printer
// "PrintLink - <printer> (<group>)" so any program can print to it.
const vpPrefix = "PrintLink - "

type vpWant struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Port    string `json:"port"`
	Group   string `json:"group"`
	Printer string `json:"printer"`
}

type vpView struct {
	Name      string `json:"name"`
	Group     string `json:"group"`
	Printer   string `json:"printer"`
	Installed bool   `json:"installed"`
}

var (
	vpMu        sync.Mutex
	vpInstalled = map[string]bool{} // names of installed PrintLink printers
	vpWanted    []vpWant
	vpLastTry   string
	vpErr       string
)

func vpKey(gid, printer string) string {
	h := sha256.Sum256([]byte(gid + "|" + printer))
	return hex.EncodeToString(h[:])[:10]
}

func vpSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\/:*?"<>|,!`, r) {
			return '-'
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	return s
}

// wantedPrinters lists the virtual printers this device should have now.
func (n *Node) wantedPrinters(spool string) []vpWant {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []vpWant
	for _, g := range n.cfg.Groups {
		d := n.groups[g.ID]
		if d == nil || g.Pending || d.Owner == n.cfg.DeviceID {
			continue
		}
		me := memberOf(d, n.cfg.DeviceID)
		if me == nil || !me.Perm.Print {
			continue
		}
		for _, p := range d.Printers {
			k := vpKey(g.ID, p)
			out = append(out, vpWant{Key: k, Name: vpPrefix + vpSafe(p) + " (" + vpSafe(d.Name) + ")", Port: spool + `\` + k + ".pdf", Group: g.ID, Printer: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func vprintersView() []vpView {
	vpMu.Lock()
	defer vpMu.Unlock()
	out := []vpView{}
	for _, w := range vpWanted {
		out = append(out, vpView{Name: w.Name, Group: w.Group, Printer: w.Printer, Installed: vpInstalled[w.Name]})
	}
	return out
}

func vprintError() string {
	vpMu.Lock()
	defer vpMu.Unlock()
	return vpErr
}
