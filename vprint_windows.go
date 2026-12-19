//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func spoolDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	if t := os.Getenv("PRINTLINK_PORT"); t != "" { // test copies use their own spool
		return filepath.Join(pd, "PrintLink", "spool-"+t)
	}
	return filepath.Join(pd, "PrintLink", "spool")
}

func installedPrinterNames() []string {
	out, err := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-Printer | ? { $_.Name -like '"+vpPrefix+"*' } | % { $_.Name }").Output()
	if err != nil {
		return nil
	}
	var names []string
	for _, l := range strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names
}

// The script runs elevated (one UAC prompt) and makes Windows' printers match want.json:
// each virtual printer uses the built-in "Microsoft Print To PDF" driver writing to its own file.
const vpScript = `$ErrorActionPreference = 'Continue'
$dir = Split-Path -Parent $MyInvocation.MyCommand.Path
$want = @(Get-Content -Raw -Encoding UTF8 (Join-Path $dir 'want.json') | ConvertFrom-Json)
$spool = Get-Content -Raw -Encoding UTF8 (Join-Path $dir 'spool.txt')
$spool = $spool.Trim()
New-Item -ItemType Directory -Force $spool | Out-Null
icacls $spool /grant '*S-1-5-32-545:(OI)(CI)M' /T /Q | Out-Null
$names = @($want | % { $_.name })
Get-Printer | ? { $_.Name -like 'PrintLink - *' -and $names -notcontains $_.Name -and $_.PortName -like ($spool + '\*') } | % {
  $p = $_.PortName; Remove-Printer -Name $_.Name; Remove-PrinterPort -Name $p -ErrorAction SilentlyContinue }
foreach ($w in $want) {
  if (-not (Get-PrinterPort -Name $w.port -ErrorAction SilentlyContinue)) { Add-PrinterPort -Name $w.port }
  if (-not (Get-Printer -Name $w.name -ErrorAction SilentlyContinue)) { Add-Printer -Name $w.name -DriverName 'Microsoft Print To PDF' -PortName $w.port }
  Set-Printer -Name $w.name -KeepPrintedJobs $true -ErrorAction SilentlyContinue
}
'done' | Set-Content -Encoding UTF8 (Join-Path $dir 'result.txt')
`

const vpScriptVersion = "2"

func vpFolder() string {
	d := filepath.Join(dataDir(), "vprint")
	os.MkdirAll(d, 0700)
	return d
}

// vprintSync installs/removes virtual printers when the wanted set changed. force=true retries
// even if the user declined the last UAC prompt for the same set.
func vprintSync(force bool) {
	if os.Getenv("PRINTLINK_NOVPRINT") != "" { // test copies that must not touch Windows printers
		return
	}
	spool := spoolDir()
	want := node.wantedPrinters(spool)
	inst := map[string]bool{}
	for _, nm := range installedPrinterNames() {
		inst[nm] = true
	}
	vpMu.Lock()
	vpWanted, vpInstalled = want, inst
	vpMu.Unlock()
	need := false
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[w.Name] = true
		if !inst[w.Name] {
			need = true
		}
	}
	for nm := range inst {
		if !wantSet[nm] && strings.HasPrefix(nm, vpPrefix) {
			need = true
		}
	}
	applied, _ := os.ReadFile(filepath.Join(vpFolder(), "applied.txt"))
	if len(want) > 0 && string(applied) != vpScriptVersion {
		need = true
	}
	if !need {
		vpMu.Lock()
		vpErr = ""
		vpMu.Unlock()
		return
	}
	j, _ := json.Marshal(want)
	sig := string(j)
	vpMu.Lock()
	if !force && sig == vpLastTry {
		vpMu.Unlock()
		return
	}
	vpLastTry = sig
	vpMu.Unlock()
	d := vpFolder()
	os.WriteFile(filepath.Join(d, "want.json"), j, 0600)
	os.WriteFile(filepath.Join(d, "spool.txt"), []byte(spool), 0600)
	os.WriteFile(filepath.Join(d, "sync.ps1"), append([]byte{0xEF, 0xBB, 0xBF}, []byte(vpScript)...), 0600)
	os.Remove(filepath.Join(d, "result.txt"))
	logf("กำลังสร้าง/ปรับเครื่องพิมพ์เสมือน — Windows จะถามยืนยันสิทธิ์ผู้ดูแล")
	ps := fmt.Sprintf("Start-Process powershell -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile','-ExecutionPolicy','Bypass','-File','%s'", strings.ReplaceAll(filepath.Join(d, "sync.ps1"), "'", "''"))
	err := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
	if _, e2 := os.Stat(filepath.Join(d, "result.txt")); err != nil || e2 != nil {
		vpMu.Lock()
		vpErr = "ยังสร้างเครื่องพิมพ์เสมือนไม่ได้ (ไม่ได้กดยืนยันสิทธิ์ผู้ดูแล) — กด \"สร้างเครื่องพิมพ์เสมือน\" เพื่อลองใหม่"
		vpMu.Unlock()
		logf("สร้างเครื่องพิมพ์เสมือนไม่สำเร็จ")
		return
	}
	inst = map[string]bool{}
	for _, nm := range installedPrinterNames() {
		inst[nm] = true
	}
	vpMu.Lock()
	vpInstalled, vpErr = inst, ""
	vpMu.Unlock()
	os.WriteFile(filepath.Join(d, "applied.txt"), []byte(vpScriptVersion), 0600)
	logf("เครื่องพิมพ์เสมือนพร้อมใช้ %d เครื่อง", len(want))
}

func vprintApply() { go vprintSync(true) }

var vpPokeCh = make(chan struct{}, 1)

func vprintPoke() {
	select {
	case vpPokeCh <- struct{}{}:
	default:
	}
}

// document names of jobs being spooled, read from the Windows print queue
var vpDocNames = map[string]string{}

func jobDocName(printer string) string {
	out, err := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; $p='"+strings.ReplaceAll(printer, "'", "''")+"'; $j = @(Get-PrintJob -PrinterName $p | Sort-Object Id -Descending); if ($j.Count) { $j[0].DocumentName }; $j | ? { $_.JobStatus -match 'Printed' } | Remove-PrintJob -ErrorAction SilentlyContinue").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// virtualPrinterLoop keeps the printers in step and sends every page printed to them.
func virtualPrinterLoop() {
	time.Sleep(8 * time.Second)
	last := time.Time{}
	for {
		select {
		case <-vpPokeCh:
			time.Sleep(3 * time.Second) // let the group document arrive
			last = time.Time{}
		default:
		}
		if time.Since(last) > 15*time.Second {
			last = time.Now()
			vprintSync(false)
		}
		collectSpool()
		time.Sleep(1500 * time.Millisecond)
	}
}

func collectSpool() {
	vpMu.Lock()
	byKey := map[string]vpWant{}
	for _, w := range vpWanted {
		byKey[w.Key] = w
	}
	vpMu.Unlock()
	des, err := os.ReadDir(spoolDir())
	if err != nil {
		return
	}
	for _, d := range des {
		name := d.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
			continue
		}
		full := filepath.Join(spoolDir(), name)
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		// the spooler keeps the file open while writing; a rename only succeeds once it is done
		key := strings.TrimSuffix(name, filepath.Ext(name))
		taking := full + "." + randID(6) + ".taking"
		if os.Rename(full, taking) != nil {
			if _, ok := vpDocNames[key]; !ok { // still spooling: note the document's name
				if w, ok := byKey[key]; ok {
					vpDocNames[key] = jobDocName(w.Name)
				}
			}
			continue
		}
		data, err := os.ReadFile(taking)
		os.Remove(taking)
		w, ok := byKey[key]
		doc := vpDocNames[key]
		delete(vpDocNames, key)
		if err != nil || !ok {
			continue
		}
		if doc == "" {
			doc = jobDocName(w.Name)
		}
		file := "งานพิมพ์ " + time.Now().Format("15-04-05") + ".pdf"
		if doc = vpSafe(strings.TrimSpace(doc)); doc != "" {
			file = strings.TrimSuffix(doc, filepath.Ext(doc)) + ".pdf"
		}
		logf("รับงานจากเครื่องพิมพ์เสมือน %s", w.Name)
		o := node.PrintDefaults(w.Group, w.Printer)
		go func(w vpWant, data []byte, file string) {
			if err := node.Print(w.Group, w.Printer, o, file, data); err != nil {
				logf("ส่งงานพิมพ์ไม่สำเร็จ: %v", err)
			}
		}(w, data, file)
	}
}
