package main

import (
	"fmt"
	"sort"
	"strings"
)

type ProcStat struct {
	PID  uint32  `json:"pid"`
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"` // % of whole machine
	Mem  uint64  `json:"mem"` // bytes
	IO   float64 `json:"io"`  // bytes/s
}

type AppGroup struct {
	Name     string  `json:"name"`  // friendly name
	Exe      string  `json:"exe"`   // image name
	Count    int     `json:"count"` // number of processes
	CPU      float64 `json:"cpu"`
	Mem      uint64  `json:"mem"`
	IO       float64 `json:"io"`
	Category string  `json:"category,omitempty"`
}

type Finding struct {
	Level  string `json:"level"` // bad, warn, info, ok
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
	Action string `json:"action,omitempty"` // UI action id
}

type Snapshot struct {
	Cores       int        `json:"cores"`
	CPU         float64    `json:"cpu"`
	Disk        float64    `json:"disk"`
	DiskKnown   bool       `json:"diskKnown"`
	MemTotal    uint64     `json:"memTotal"`
	MemUsed     uint64     `json:"memUsed"`
	CommitTotal uint64     `json:"commitTotal"`
	CommitUsed  uint64     `json:"commitUsed"`
	UptimeHours float64    `json:"uptimeHours"`
	SysDrive    string     `json:"sysDrive"`
	DriveFree   uint64     `json:"driveFree"`
	DriveTotal  uint64     `json:"driveTotal"`
	PowerPlan   string     `json:"powerPlan"`
	PowerSaver  bool       `json:"powerSaver"`
	Apps        []AppGroup `json:"apps"`
	ProcCount   int        `json:"procCount"`
	Findings    []Finding  `json:"findings"`
}

// Known background culprits, by lower-case image name.
type known struct {
	name, category string
}

var knownProcs = map[string]known{
	"searchindexer.exe":         {"Windows Search indexer", "search"},
	"searchprotocolhost.exe":    {"Windows Search indexer", "search"},
	"searchfilterhost.exe":      {"Windows Search indexer", "search"},
	"msmpeng.exe":               {"Microsoft Defender", "defender"},
	"mpdefendercoreservice.exe": {"Microsoft Defender", "defender"},
	"nissrv.exe":                {"Microsoft Defender", "defender"},
	"mssense.exe":               {"Microsoft Defender", "defender"},
	"tiworker.exe":              {"Windows Update", "update"},
	"trustedinstaller.exe":      {"Windows Update", "update"},
	"mousocoreworker.exe":       {"Windows Update", "update"},
	"usocoreworker.exe":         {"Windows Update", "update"},
	"wuauclt.exe":               {"Windows Update", "update"},
	"compattelrunner.exe":       {"Windows telemetry scan", "telemetry"},
	"onedrive.exe":              {"OneDrive", "sync"},
	"googledrivefs.exe":         {"Google Drive", "sync"},
	"dropbox.exe":               {"Dropbox", "sync"},
	"chrome.exe":                {"Google Chrome", "browser"},
	"msedge.exe":                {"Microsoft Edge", "browser"},
	"firefox.exe":               {"Firefox", "browser"},
	"brave.exe":                 {"Brave", "browser"},
	"opera.exe":                 {"Opera", "browser"},
	"msedgewebview2.exe":        {"Edge WebView (used by apps)", "webview"},
	"ms-teams.exe":              {"Microsoft Teams", "chat"},
	"teams.exe":                 {"Microsoft Teams", "chat"},
	"slack.exe":                 {"Slack", "chat"},
	"discord.exe":               {"Discord", "chat"},
	"zoom.exe":                  {"Zoom", "chat"},
	"outlook.exe":               {"Outlook", ""},
	"olk.exe":                   {"Outlook (new)", ""},
	"code.exe":                  {"VS Code", "dev"},
	"idea64.exe":                {"IntelliJ IDEA", "dev"},
	"pycharm64.exe":             {"PyCharm", "dev"},
	"studio64.exe":              {"Android Studio", "dev"},
	"java.exe":                  {"Java", "dev"},
	"javaw.exe":                 {"Java", "dev"},
	"node.exe":                  {"Node.js", "dev"},
	"python.exe":                {"Python", "dev"},
	"dbeaver.exe":               {"DBeaver", "dev"},
	"vmmem":                     {"WSL / Docker virtual machine", "vm"},
	"vmmemwsl":                  {"WSL virtual machine", "vm"},
	"vmmem.exe":                 {"WSL / Docker virtual machine", "vm"},
	"com.docker.backend.exe":    {"Docker Desktop", "vm"},
	"docker desktop.exe":        {"Docker Desktop", "vm"},
	"vmwp.exe":                  {"Hyper-V virtual machine", "vm"},
	"explorer.exe":              {"File Explorer / desktop", ""},
	"dwm.exe":                   {"Desktop Window Manager", ""},
	"svchost.exe":               {"Windows services (svchost)", ""},
	"system":                    {"Windows kernel (System)", ""},
	"memory compression":        {"Memory compression", "memcomp"},
	"widgets.exe":               {"Widgets", "widgets"},
	"widgetservice.exe":         {"Widgets", "widgets"},
	"phoneexperiencehost.exe":   {"Phone Link", ""},
	"steam.exe":                 {"Steam", ""},
	"steamwebhelper.exe":        {"Steam", ""},
}

func friendly(exe string) (string, string) {
	if k, ok := knownProcs[strings.ToLower(exe)]; ok {
		return k.name, k.category
	}
	n := strings.TrimSuffix(exe, ".exe")
	n = strings.TrimSuffix(n, ".EXE")
	return n, ""
}

const gb = 1 << 30

func buildSnapshot(s *Snapshot, procs []ProcStat) {
	s.ProcCount = len(procs)
	groups := map[string]*AppGroup{}
	for _, p := range procs {
		name, cat := friendly(p.Name)
		g := groups[name]
		if g == nil {
			g = &AppGroup{Name: name, Exe: p.Name, Category: cat}
			groups[name] = g
		}
		g.Count++
		g.CPU += p.CPU
		g.Mem += p.Mem
		g.IO += p.IO
	}
	for _, g := range groups {
		s.Apps = append(s.Apps, *g)
	}
	sort.Slice(s.Apps, func(i, j int) bool {
		// Rank by a blend of CPU, memory share and I/O so the real hogs float up.
		si := s.Apps[i].CPU*2 + float64(s.Apps[i].Mem)/float64(max64(s.MemTotal, 1))*100 + s.Apps[i].IO/(5<<20)
		sj := s.Apps[j].CPU*2 + float64(s.Apps[j].Mem)/float64(max64(s.MemTotal, 1))*100 + s.Apps[j].IO/(5<<20)
		return si > sj
	})
	if len(s.Apps) > 25 {
		s.Apps = s.Apps[:25]
	}
	s.Findings = findings(s, groups)
}

func max64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func topBy(groups map[string]*AppGroup, less func(a, b *AppGroup) bool, n int) []*AppGroup {
	var all []*AppGroup
	for _, g := range groups {
		all = append(all, g)
	}
	sort.Slice(all, func(i, j int) bool { return less(all[j], all[i]) })
	if len(all) > n {
		all = all[:n]
	}
	return all
}

func names(gs []*AppGroup, f func(*AppGroup) string) string {
	var parts []string
	for _, g := range gs {
		parts = append(parts, g.Name+" ("+f(g)+")")
	}
	return strings.Join(parts, ", ")
}

func hb(n uint64) string {
	f := float64(n)
	u := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for f >= 1024 && i < len(u)-1 {
		f /= 1024
		i++
	}
	if f >= 100 || i == 0 {
		return fmt.Sprintf("%.0f %s", f, u[i])
	}
	return fmt.Sprintf("%.1f %s", f, u[i])
}

func findings(s *Snapshot, groups map[string]*AppGroup) []Finding {
	var f []Finding
	memPct := 100 * float64(s.MemUsed) / float64(max64(s.MemTotal, 1))
	commitPct := 100 * float64(s.CommitUsed) / float64(max64(s.CommitTotal, 1))
	cat := map[string]*AppGroup{}
	for _, g := range groups {
		if g.Category == "" {
			continue
		}
		if c := cat[g.Category]; c == nil {
			cp := *g
			cat[g.Category] = &cp
		} else {
			c.CPU += g.CPU
			c.Mem += g.Mem
			c.IO += g.IO
			c.Count += g.Count
		}
	}
	busy := func(c string, cpu float64, io float64) *AppGroup {
		if g := cat[c]; g != nil && (g.CPU >= cpu || g.IO >= io) {
			return g
		}
		return nil
	}

	// Whole-machine pressure.
	if s.CPU >= 85 {
		top := topBy(groups, func(a, b *AppGroup) bool { return a.CPU < b.CPU }, 3)
		f = append(f, Finding{"bad", fmt.Sprintf("CPU is maxed out (%.0f%%)", s.CPU),
			"Busiest: " + names(top, func(g *AppGroup) string { return fmt.Sprintf("%.0f%%", g.CPU) }),
			"Close or wait for the busiest app. If it's always the same background app, turn it off in the Startup tab.", ""})
	}
	if memPct >= 85 || commitPct >= 90 {
		top := topBy(groups, func(a, b *AppGroup) bool { return a.Mem < b.Mem }, 4)
		f = append(f, Finding{"bad", fmt.Sprintf("Running low on memory (%.0f%% of %s used)", memPct, hb(s.MemTotal)),
			"Biggest users: " + names(top, func(g *AppGroup) string { return hb(g.Mem) }),
			"Windows is moving memory to disk, which makes everything slow. Close the biggest apps or browser tabs. If this happens daily, more RAM is the real fix.", ""})
	} else if memPct >= 75 {
		f = append(f, Finding{"warn", fmt.Sprintf("Memory is getting full (%.0f%% used)", memPct),
			"Fine for now, but opening more apps will slow things down.", "Close apps you aren't using.", ""})
	}
	if s.DiskKnown && s.Disk >= 90 {
		top := topBy(groups, func(a, b *AppGroup) bool { return a.IO < b.IO }, 3)
		f = append(f, Finding{"bad", fmt.Sprintf("Disk is the bottleneck (%.0f%% busy)", s.Disk),
			"Most disk activity: " + names(top, func(g *AppGroup) string { return hb(uint64(g.IO)) + "/s" }),
			"Apps wait for the disk. This is common on hard drives; an SSD fixes it. Otherwise wait for the busy app to finish.", ""})
	}

	// Known background culprits.
	if g := busy("search", 8, 3<<20); g != nil {
		f = append(f, Finding{"warn", "Windows Search is indexing your files",
			fmt.Sprintf("Using %.0f%% CPU and %s/s of disk.", g.CPU, hb(uint64(g.IO))),
			"It usually settles after a while. If it keeps happening, turn off search indexing in Tuning.", "tab:tune"})
	}
	if g := busy("defender", 10, 8<<20); g != nil {
		f = append(f, Finding{"warn", "Microsoft Defender is scanning",
			fmt.Sprintf("Using %.0f%% CPU and %s/s of disk.", g.CPU, hb(uint64(g.IO))),
			"Let it finish. If it hits your build or data folders constantly, add those project folders as exclusions in Windows Security (only folders you trust).", "open:settings-defender"})
	}
	if g := busy("update", 5, 3<<20); g != nil {
		f = append(f, Finding{"warn", "Windows Update is installing in the background",
			fmt.Sprintf("Using %.0f%% CPU and %s/s of disk.", g.CPU, hb(uint64(g.IO))),
			"Let it finish, then restart when Windows asks.", "open:settings-update"})
	}
	if g := busy("telemetry", 5, 2<<20); g != nil {
		f = append(f, Finding{"warn", "Windows compatibility/telemetry scan is running",
			fmt.Sprintf("Using %.0f%% CPU.", g.CPU), "Turn on “Reduce telemetry” in Tuning.", "tab:tune"})
	}
	if g := busy("sync", 10, 5<<20); g != nil {
		f = append(f, Finding{"warn", g.Name + " is syncing",
			fmt.Sprintf("Using %.0f%% CPU and %s/s of disk.", g.CPU, hb(uint64(g.IO))),
			"Pause syncing from its tray icon while you need full speed.", ""})
	}
	if g := cat["browser"]; g != nil && (g.Mem >= 3*gb || float64(g.Mem) >= float64(s.MemTotal)*0.3) {
		f = append(f, Finding{"warn", fmt.Sprintf("Browsers are using %s of memory", hb(g.Mem)),
			fmt.Sprintf("%d browser processes running.", g.Count),
			"Close tabs you don't need, and turn on Memory Saver (Chrome) or Sleeping tabs (Edge).", ""})
	}
	if g := cat["vm"]; g != nil && g.Mem >= 2*gb {
		f = append(f, Finding{"warn", fmt.Sprintf("WSL / Docker is holding %s of memory", hb(g.Mem)),
			"The Linux VM keeps memory even after your containers stop.",
			"Run `wsl --shutdown` when you're done, or cap it with memory=6GB in %UserProfile%\\.wslconfig.", ""})
	}
	if g := cat["chat"]; g != nil && g.Mem >= 1200<<20 {
		f = append(f, Finding{"info", fmt.Sprintf("Chat apps are using %s", hb(g.Mem)),
			g.Name + " and similar apps are web browsers underneath.", "Quit them from the tray when you need the memory.", ""})
	}
	if g := cat["widgets"]; g != nil && g.Mem >= 150<<20 {
		f = append(f, Finding{"info", "Widgets are running in the background",
			fmt.Sprintf("Using %s.", hb(g.Mem)), "Turn off Widgets in Tuning.", "tab:tune"})
	}

	// Machine state.
	if s.UptimeHours >= 24*7 {
		f = append(f, Finding{"warn", fmt.Sprintf("Not restarted for %.0f days", s.UptimeHours/24),
			"Long uptimes build up leaked memory and pending updates. Shutting down with Fast Startup on doesn't count as a restart.",
			"Restart (not shut down) your PC.", ""})
	}
	if s.DriveTotal > 0 {
		freePct := 100 * float64(s.DriveFree) / float64(s.DriveTotal)
		if freePct < 10 || s.DriveFree < 15*gb {
			f = append(f, Finding{"bad", fmt.Sprintf("Only %s free on %s", hb(s.DriveFree), s.SysDrive),
				"Windows needs free space for updates, the page file and caches.", "Free up space with Sweepkit or Storage Sense.", "open:settings-storage"})
		}
	}
	if s.PowerSaver {
		f = append(f, Finding{"bad", "Power saver plan is on", "The CPU is being held back to save power.",
			"Turn on “High performance power plan” in Tuning.", "tab:tune"})
	}
	if len(f) == 0 {
		f = append(f, Finding{"ok", "Nothing is slowing your PC right now",
			fmt.Sprintf("CPU %.0f%%, memory %.0f%% used.", s.CPU, memPct),
			"If it still feels slow, check the Startup and Health tabs.", ""})
	}
	order := map[string]int{"bad": 0, "warn": 1, "info": 2, "ok": 3}
	sort.SliceStable(f, func(i, j int) bool { return order[f[i].Level] < order[f[j].Level] })
	return f
}
