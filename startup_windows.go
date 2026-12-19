//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const approvedBase = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\`

type startSource struct {
	root     string
	runPath  string // where the command lives ("" for startup folders)
	folder   string // startup folder
	approved string // StartupApproved sub-key
	where    string
	admin    bool
}

func startSources() []startSource {
	return []startSource{
		{"HKCU", `Software\Microsoft\Windows\CurrentVersion\Run`, "", "Run", "Registry (you)", false},
		{"HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, "", "Run", "Registry (all users)", true},
		{"HKLM", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`, "", "Run32", "Registry (all users, 32-bit)", true},
		{"HKCU", "", filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`), "StartupFolder", "Startup folder (you)", false},
		{"HKLM", "", filepath.Join(os.Getenv("ProgramData"), `Microsoft\Windows\Start Menu\Programs\StartUp`), "StartupFolder", "Startup folder (all users)", true},
	}
}

// approvedEnabled reads Task Manager's enable/disable flag. Missing = enabled; odd first byte = disabled.
func approvedEnabled(root, sub, name string) bool {
	p, err := readReg(root, approvedBase+sub, name)
	if err != nil || !p.Exists || len(p.Bin) == 0 {
		return true
	}
	return p.Bin[0]&1 == 0
}

func approvedValue(enabled bool) []byte {
	b := make([]byte, 12)
	if enabled {
		b[0] = 0x02
		return b
	}
	b[0] = 0x03
	now := windows.NsecToFiletime(time.Now().UnixNano())
	binary.LittleEndian.PutUint32(b[4:], now.LowDateTime)
	binary.LittleEndian.PutUint32(b[8:], now.HighDateTime)
	return b
}

// exeFromCommand pulls the program path out of a command line.
func exeFromCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if x, err := registry.ExpandString(cmd); err == nil {
		cmd = x
	}
	if strings.HasPrefix(cmd, `"`) {
		if i := strings.Index(cmd[1:], `"`); i >= 0 {
			return cmd[1 : i+1]
		}
	}
	low := strings.ToLower(cmd)
	if i := strings.Index(low, ".exe"); i >= 0 {
		return cmd[:i+4]
	}
	if f := strings.Fields(cmd); len(f) > 0 {
		return f[0]
	}
	return cmd
}

type procAgg struct {
	mem  uint64
	cpu  float64
	n    int
	pids map[uint32]bool
}

func procTable() (byName map[string]*procAgg, byPID map[uint32]procSample) {
	byName = map[string]*procAgg{}
	byPID = sampleProcesses()
	for pid, p := range byPID {
		k := strings.ToLower(p.Name)
		a := byName[k]
		if a == nil {
			a = &procAgg{pids: map[uint32]bool{}}
			byName[k] = a
		}
		a.mem += p.Mem
		a.cpu += float64(p.CPU) / 1e7
		a.n++
		a.pids[pid] = true
	}
	return
}

func listStartupApps(byName map[string]*procAgg, undo map[string]UndoEntry) []StartupItem {
	var items []StartupItem
	var lnks []string
	lnkIdx := map[string]int{}
	for _, src := range startSources() {
		if src.runPath != "" {
			rk, _ := rootKey(src.root)
			k, err := registry.OpenKey(rk, src.runPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
			if err != nil {
				continue
			}
			names, _ := k.ReadValueNames(-1)
			for _, n := range names {
				if n == "" {
					continue
				}
				cmd, _, err := k.GetStringValue(n)
				if err != nil {
					continue
				}
				items = append(items, StartupItem{
					ID: "app|" + src.root + "|" + src.approved + "|" + n, Kind: "app", Name: n, Command: cmd,
					Where: src.where, Admin: src.admin, Enabled: approvedEnabled(src.root, src.approved, n), exe: exeFromCommand(cmd),
				})
			}
			k.Close()
			continue
		}
		entries, _ := os.ReadDir(src.folder)
		for _, e := range entries {
			if e.IsDir() || strings.EqualFold(e.Name(), "desktop.ini") {
				continue
			}
			full := filepath.Join(src.folder, e.Name())
			it := StartupItem{
				ID: "app|" + src.root + "|" + src.approved + "|" + e.Name(), Kind: "app",
				Name: strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), Command: full,
				Where: src.where, Admin: src.admin, Enabled: approvedEnabled(src.root, src.approved, e.Name()), exe: full,
			}
			if strings.EqualFold(filepath.Ext(full), ".lnk") {
				lnkIdx[full] = len(items)
				lnks = append(lnks, full)
			}
			items = append(items, it)
		}
	}
	// Resolve shortcut targets in one PowerShell call.
	if len(lnks) > 0 {
		var quoted []string
		for _, l := range lnks {
			quoted = append(quoted, psQuote(l))
		}
		script := `$s=New-Object -ComObject WScript.Shell; $r=@{}; foreach($p in @(` + strings.Join(quoted, ",") + `)){ try { $l=$s.CreateShortcut($p); $r[$p]=($l.TargetPath + ' ' + $l.Arguments).Trim() } catch {} }; $r | ConvertTo-Json -Compress`
		if out, err := ps(script); err == nil {
			var m map[string]string
			if json.Unmarshal(out, &m) == nil {
				for p, t := range m {
					if i, ok := lnkIdx[p]; ok && t != "" {
						items[i].Command = t
						items[i].exe = exeFromCommand(t)
					}
				}
			}
		}
	}
	for i := range items {
		it := &items[i]
		if a := byName[strings.ToLower(filepath.Base(it.exe))]; a != nil {
			it.Running, it.Mem, it.CPUSecs = true, a.mem, a.cpu
		}
		it.Impact = impactOf(it.Running, it.Mem, it.CPUSecs)
		if _, ok := undo["startapp:"+it.ID]; ok {
			it.Undo = true
		}
		low := strings.ToLower(it.Name + " " + it.Command)
		for _, p := range []string{"securityhealth", "windowsdefender", "msmpeng", "realtek", "igfx", "synaptics", "elan"} {
			if strings.Contains(low, p) {
				it.Protect = "Part of Windows security or a hardware driver. Leave it on unless you know you don't need it."
			}
		}
	}
	return items
}

type startAppPrev struct {
	Root, Sub, Name string
	Approved        regPrev
}

func setStartApp(id string, enabled bool) error {
	parts := strings.SplitN(id, "|", 4)
	if len(parts) != 4 {
		return errors.New("bad id")
	}
	root, sub, name := parts[1], parts[2], parts[3]
	if root == "HKLM" && !isAdmin() {
		return errNeedAdmin
	}
	cur, err := readReg(root, approvedBase+sub, name)
	if err != nil {
		return err
	}
	if err := remember("startapp:"+id, "startapp", "Startup app: "+name, startAppPrev{root, sub, name, cur}); err != nil {
		return err
	}
	return writeReg(regPrev{Root: root, Path: approvedBase + sub, Name: name, Exists: true, Type: registry.BINARY, Bin: approvedValue(enabled)})
}

func restoreStartApp(e UndoEntry) error {
	var p startAppPrev
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	return writeReg(p.Approved)
}

// ---- Services that start automatically (third-party only) ------------------

func listStartupServices(byPID map[uint32]procSample, undo map[string]UndoEntry) []StartupItem {
	m, err := openSCM(false)
	if err != nil {
		return nil
	}
	defer windows.CloseServiceHandle(m.Handle)
	names, err := m.ListServices()
	if err != nil {
		return nil
	}
	win := strings.ToLower(os.Getenv("SystemRoot"))
	var items []StartupItem
	for _, n := range names {
		s, err := openService(m, n, false)
		if err != nil {
			continue
		}
		c, err1 := s.Config()
		st, err2 := s.Query()
		s.Close()
		if err1 != nil || err2 != nil {
			continue
		}
		mode := startMode(c)
		_, wasChanged := undo["svc:"+n]
		if mode != "auto" && mode != "delayed" && !wasChanged {
			continue
		}
		path := strings.ToLower(c.BinaryPathName)
		// Skip Windows' own services and drivers; those belong in Tuning, not here.
		if (win != "" && strings.Contains(path, win)) || strings.Contains(path, `\microsoft\`) || strings.Contains(path, "windows defender") || c.ServiceType&0x30 == 0 {
			continue
		}
		it := StartupItem{
			ID: "svc|" + n, Kind: "service", Name: c.DisplayName, Command: c.BinaryPathName,
			Where: "Service: " + n, Mode: mode, Admin: true, Enabled: mode == "auto" || mode == "delayed", Undo: wasChanged,
		}
		if st.ProcessId != 0 {
			if p, ok := byPID[st.ProcessId]; ok {
				it.Running, it.Mem, it.CPUSecs = true, p.Mem, float64(p.CPU)/1e7
			}
		}
		it.Impact = impactOf(it.Running, it.Mem, it.CPUSecs)
		low := strings.ToLower(c.DisplayName + " " + n + " " + path)
		for _, p := range []string{"antivirus", "security", "defender", "endpoint", "firewall", "vpn", "bitdefender", "kaspersky", "norton", "mcafee", "eset", "sophos", "crowdstrike", "sentinel", "nvidia display", "nvdisplay", "audio", "realtek", "intel(r) graphics", "amd external", "bluetooth", "touchpad", "synaptics"} {
			if strings.Contains(low, p) {
				it.Protect = "Security, VPN or hardware software. Changing it could stop it working."
				break
			}
		}
		items = append(items, it)
	}
	return items
}

// ---- Scheduled tasks (third-party only) -------------------------------------

type taskInfo struct {
	Path     string `json:"Path"`
	Name     string `json:"Name"`
	State    string `json:"State"`
	Triggers string `json:"Triggers"`
	Action   string `json:"Action"`
	Author   string `json:"Author"`
}

func listTasks(byName map[string]*procAgg, undo map[string]UndoEntry) []StartupItem {
	out, err := ps(`$r=@(Get-ScheduledTask | Where-Object { $_.TaskPath -notlike '\Microsoft\*' } | ForEach-Object {
  $t=$_
  [pscustomobject]@{ Path=$t.TaskPath; Name=$t.TaskName; State="$($t.State)"; Author="$($t.Author)";
    Triggers=((@($t.Triggers) | Where-Object { $_ } | ForEach-Object { $_.CimClass.CimClassName }) -join ',');
    Action=((@($t.Actions) | Where-Object { $_ } | ForEach-Object { ("$($_.Execute) $($_.Arguments)").Trim() }) -join '; ') } })
ConvertTo-Json -InputObject $r -Compress -Depth 3`)
	if err != nil {
		return nil
	}
	var tasks []taskInfo
	if json.Unmarshal(out, &tasks) != nil {
		return nil
	}
	var items []StartupItem
	for _, t := range tasks {
		it := StartupItem{
			ID: "task|" + t.Path + t.Name, Kind: "task", Name: t.Name, Command: t.Action,
			Where: "Task Scheduler " + t.Path, Enabled: t.State != "Disabled", Trigger: triggerLabel(t.Triggers),
		}
		if a := byName[strings.ToLower(filepath.Base(exeFromCommand(t.Action)))]; a != nil && t.Action != "" {
			it.Running, it.Mem, it.CPUSecs = true, a.mem, a.cpu
		}
		it.Impact = impactOf(it.Running, it.Mem, it.CPUSecs)
		_, it.Undo = undo["task:"+t.Path+t.Name]
		items = append(items, it)
	}
	return items
}

func triggerLabel(s string) string {
	labels := map[string]string{
		"MSFT_TaskLogonTrigger": "At sign-in", "MSFT_TaskBootTrigger": "At startup", "MSFT_TaskDailyTrigger": "Daily",
		"MSFT_TaskWeeklyTrigger": "Weekly", "MSFT_TaskTimeTrigger": "Scheduled", "MSFT_TaskIdleTrigger": "When idle",
		"MSFT_TaskEventTrigger": "On an event", "MSFT_TaskRegistrationTrigger": "When created",
		"MSFT_TaskSessionStateChangeTrigger": "On unlock/connect",
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(s, ",") {
		l := labels[strings.TrimSpace(t)]
		if l == "" {
			l = "Other"
		}
		if t != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return "On demand"
	}
	return strings.Join(out, ", ")
}

type taskPrev struct {
	Path, Name string
	Enabled    bool
}

func splitTaskID(id string) (string, string) {
	full := strings.TrimPrefix(id, "task|")
	i := strings.LastIndex(full, `\`)
	return full[:i+1], full[i+1:]
}

func setTask(path, name string, enabled bool) error {
	verb := "Disable-ScheduledTask"
	if enabled {
		verb = "Enable-ScheduledTask"
	}
	_, err := ps(verb + ` -TaskPath ` + psQuote(path) + ` -TaskName ` + psQuote(name) + ` | Out-Null; '{}'`)
	return err
}

func restoreTask(e UndoEntry) error {
	var p taskPrev
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	return setTask(p.Path, p.Name, p.Enabled)
}

func registerStartup() {
	register("startup.list", func(json.RawMessage) (any, error) {
		byName, byPID := procTable()
		undo := loadUndo().Entries
		all := listStartupApps(byName, undo)
		all = append(all, listStartupServices(byPID, undo)...)
		all = append(all, listTasks(byName, undo)...)
		rank := map[string]int{"High": 0, "Medium": 1, "Low": 2, "Not running": 3}
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].Kind != all[j].Kind {
				return all[i].Kind < all[j].Kind
			}
			if rank[all[i].Impact] != rank[all[j].Impact] {
				return rank[all[i].Impact] < rank[all[j].Impact]
			}
			return strings.ToLower(all[i].Name) < strings.ToLower(all[j].Name)
		})
		return map[string]any{"items": all, "uptimeHours": uptime().Hours()}, nil
	})
	register("startup.set", func(args json.RawMessage) (any, error) {
		var a struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
		changeMu.Lock()
		defer changeMu.Unlock()
		switch {
		case strings.HasPrefix(a.ID, "app|"):
			return nil, setStartApp(a.ID, a.Enabled)
		case strings.HasPrefix(a.ID, "svc|"):
			name := strings.TrimPrefix(a.ID, "svc|")
			mode := "manual"
			if a.Enabled {
				mode = "auto"
				if e, ok := lookupUndo("svc:" + name); ok {
					var p svcPrev
					if json.Unmarshal(e.Prev, &p) == nil && (p.Mode == "auto" || p.Mode == "delayed") {
						mode = p.Mode
					}
				}
			}
			return nil, changeService(name, "Startup service: "+name, mode, false)
		case strings.HasPrefix(a.ID, "task|"):
			path, name := splitTaskID(a.ID)
			cur := true
			if out, err := ps(`"$((Get-ScheduledTask -TaskPath ` + psQuote(path) + ` -TaskName ` + psQuote(name) + `).State)"`); err == nil {
				cur = !strings.Contains(string(out), "Disabled")
			}
			if err := remember("task:"+path+name, "task", "Scheduled task: "+name, taskPrev{path, name, cur}); err != nil {
				return nil, err
			}
			if err := setTask(path, name, a.Enabled); err != nil {
				return nil, fmt.Errorf("%v", err)
			}
			return nil, nil
		}
		return nil, errors.New("unknown item")
	})
}
