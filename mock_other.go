//go:build !windows

// Demo backend for building and testing the UI on Linux/macOS.
// Nothing here touches the system: it returns realistic sample data.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

var nativeWindow = false

func runWindow() bool              { return false }
func isAdmin() bool                { return os.Getenv("JETKIT_MOCK_ADMIN") != "" }
func showError(msg string)         { fmt.Fprintln(os.Stderr, msg) }
func restoreEntry(UndoEntry) error { return nil }

func openURL(u string) {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	exec.Command(cmd, u).Start()
}

var (
	mockMu     sync.Mutex
	mockTweaks = map[string]bool{"gamedvr": true}
	mockStart  = map[string]bool{}
)

type mockTweak struct {
	id, group, name, desc, note string
	admin, rec                  bool
}

var mockTweakList = []mockTweak{
	{"power", "Power", "High performance power plan", "Keeps the CPU at full speed instead of slowing it down to save power. The biggest single speed-up on many PCs.", "On a laptop running on battery, the battery drains faster.", false, true},
	{"animations", "Visual effects", "Turn off animations", "Windows open, close, minimise and switch instantly instead of fading and sliding.", "Some changes show after you sign out and back in.", false, true},
	{"transparency", "Visual effects", "Turn off transparency", "Solid taskbar, Start menu and windows. Saves GPU work, which helps most on laptops with built-in graphics.", "", false, true},
	{"menudelay", "Visual effects", "Faster menus", "Sub-menus open after 50 ms instead of 400 ms.", "Shows after you sign out and back in.", false, true},
	{"bgapps", "Background activity", "Stop Store apps running in the background", "Store apps (Mail, Photos, Xbox and so on) only run when you open them.", "Those apps won't show live notifications while closed.", false, true},
	{"startdelay", "Background activity", "Remove the startup-app delay", "Windows normally waits about 10 seconds after sign-in before launching startup apps. This launches them straight away.", "Best on an SSD. On an old hard drive, leave this off.", false, true},
	{"gamedvr", "Background activity", "Turn off Game Bar background recording", "Stops Xbox Game Bar from capturing gameplay in the background. Game Mode stays on.", "", false, true},
	{"widgets", "Background activity", "Turn off Widgets and the news feed", "Removes the Widgets board and the web processes that keep it updated.", "", true, true},
	{"tips", "Tips, ads and telemetry", "Turn off tips, suggestions and ads", "No suggested apps in Start, no ‘tips and tricks’ pop-ups, no silently installed promoted apps.", "", false, true},
	{"telemetry", "Tips, ads and telemetry", "Reduce telemetry", "Stops the Connected User Experiences and Telemetry service and asks Windows to send only the minimum diagnostic data.", "Windows Home and Pro keep sending ‘required’ diagnostic data.", true, true},
	{"websearch", "Search", "Turn off web results in Start search", "Start search looks only on your PC instead of also asking Bing, so results appear faster.", "", true, true},
	{"indexing", "Search", "Turn off search indexing", "Stops Windows Search from constantly reading your files in the background.", "Searching inside files, Outlook mail and File Explorer gets slower.", true, false},
}

func registerPlatform() {
	register("elevate", func(json.RawMessage) (any, error) {
		return nil, errors.New("demo mode: set JETKIT_MOCK_ADMIN=1 to simulate administrator")
	})
	register("open", func(json.RawMessage) (any, error) { return nil, nil })
	register("restorepoint", func(json.RawMessage) (any, error) {
		if !isAdmin() {
			return nil, errNeedAdmin
		}
		time.Sleep(800 * time.Millisecond)
		return map[string]bool{"ok": true}, nil
	})
	register("snapshot", func(json.RawMessage) (any, error) {
		time.Sleep(1500 * time.Millisecond)
		s := Snapshot{Cores: 8, CPU: 64, Disk: 38, DiskKnown: true, MemTotal: 16 * gb, MemUsed: 14 * gb,
			CommitTotal: 26 * gb, CommitUsed: 19 * gb, UptimeHours: 24 * 11.4, SysDrive: `C:\`, DriveFree: 41 * gb, DriveTotal: 476 * gb,
			PowerPlan: "Balanced"}
		mb := uint64(1 << 20)
		procs := []ProcStat{
			{1, "chrome.exe", 4.1, 1400 * mb, 20e3}, {2, "chrome.exe", 2.2, 900 * mb, 0}, {3, "chrome.exe", 1.0, 1100 * mb, 0},
			{4, "vmmemWSL", 6.5, 3600 * mb, 1e6}, {5, "MsMpEng.exe", 18.2, 310 * mb, 22e6}, {6, "SearchIndexer.exe", 9.4, 120 * mb, 6e6},
			{7, "Code.exe", 3.1, 820 * mb, 0}, {8, "ms-teams.exe", 1.2, 760 * mb, 0}, {9, "msedgewebview2.exe", 0.6, 540 * mb, 0},
			{10, "explorer.exe", 0.8, 180 * mb, 0}, {11, "dwm.exe", 2.4, 150 * mb, 0}, {12, "OneDrive.exe", 0.4, 90 * mb, 0},
			{13, "svchost.exe", 3.0, 620 * mb, 1e6}, {14, "Widgets.exe", 0.1, 210 * mb, 0}, {15, "python.exe", 11.7, 1300 * mb, 2e6},
		}
		buildSnapshot(&s, procs)
		return s, nil
	})
	register("startup.list", func(json.RawMessage) (any, error) {
		mockMu.Lock()
		defer mockMu.Unlock()
		mb := uint64(1 << 20)
		en := func(id string, def bool) bool {
			if v, ok := mockStart[id]; ok {
				return v
			}
			return def
		}
		it := func(id, kind, name, cmd, where string, def bool, running bool, mem uint64, cpu float64, admin bool, trig, prot string) StartupItem {
			s := StartupItem{ID: id, Kind: kind, Name: name, Command: cmd, Where: where, Enabled: en(id, def), Running: running, Mem: mem, CPUSecs: cpu, Admin: admin, Trigger: trig, Protect: prot}
			s.Impact = impactOf(running, mem, cpu)
			_, s.Undo = mockStart[id]
			if kind == "service" {
				s.Mode = "auto"
				if !s.Enabled {
					s.Mode = "manual"
				}
			}
			return s
		}
		items := []StartupItem{
			it("app|1", "app", "Microsoft Teams", `"C:\Users\ram\AppData\Local\Microsoft\WindowsApps\ms-teams.exe" msteams:system-initiated`, "Registry (you)", true, true, 760*mb, 95, false, "", ""),
			it("app|2", "app", "Docker Desktop", `"C:\Program Files\Docker\Docker\Docker Desktop.exe" -Autostart`, "Registry (you)", true, true, 410*mb, 40, false, "", ""),
			it("app|3", "app", "OneDrive", `"C:\Program Files\Microsoft OneDrive\OneDrive.exe" /background`, "Registry (you)", true, true, 90*mb, 12, false, "", ""),
			it("app|4", "app", "Spotify", `"C:\Users\ram\AppData\Roaming\Spotify\Spotify.exe" --autostart --minimized`, "Registry (you)", true, true, 240*mb, 8, false, "", ""),
			it("app|5", "app", "SecurityHealth", `%windir%\system32\SecurityHealthSystray.exe`, "Registry (all users)", true, true, 4*mb, 0.2, true, "", "Part of Windows security or a hardware driver. Leave it on unless you know you don't need it."),
			it("app|6", "app", "Zoom", `"C:\Users\ram\AppData\Roaming\Zoom\bin\Zoom.exe" --autostart`, "Startup folder (you)", false, false, 0, 0, false, "", ""),
			it("svc|1", "service", "Adobe Acrobat Update Service", `"C:\Program Files (x86)\Common Files\Adobe\ARM\1.0\armsvc.exe"`, "Service: AdobeARMservice", true, true, 3*mb, 0.4, true, "", ""),
			it("svc|2", "service", "Google Chrome Elevation Service", `"C:\Program Files\Google\Chrome\Application\elevation_service.exe"`, "Service: GoogleChromeElevationService", true, false, 0, 0, true, "", ""),
			it("svc|3", "service", "NVIDIA Display Container LS", `"C:\Windows\System32\DriverStore\FileRepository\nv_dispi.inf_amd64\Display.NvContainer\NVDisplay.Container.exe"`, "Service: NVDisplay.ContainerLocalSystem", true, true, 38*mb, 6, true, "", "Security, VPN or hardware software. Changing it could stop it working."),
			it("task|1", "task", "GoogleUpdaterTaskSystem", `C:\Program Files (x86)\Google\GoogleUpdater\updater.exe --wake`, `Task Scheduler \GoogleSystem\`, true, false, 0, 0, false, "At sign-in, Daily", ""),
			it("task|2", "task", "Opera scheduled Autoupdate", `C:\Users\ram\AppData\Local\Programs\Opera\launcher.exe --scheduledautoupdate`, `Task Scheduler \`, true, false, 0, 0, false, "At sign-in, Scheduled", ""),
			it("task|3", "task", "npcapwatchdog", `C:\Program Files\Npcap\CheckStatus.bat`, `Task Scheduler \`, true, false, 0, 0, true, "At startup", ""),
		}
		return map[string]any{"items": items, "uptimeHours": 273.6}, nil
	})
	register("startup.set", func(args json.RawMessage) (any, error) {
		var a struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		json.Unmarshal(args, &a)
		if (a.ID[:3] == "svc" || a.ID == "app|5" || a.ID == "task|3") && !isAdmin() {
			return nil, errNeedAdmin
		}
		time.Sleep(300 * time.Millisecond)
		mockMu.Lock()
		mockStart[a.ID] = a.Enabled
		mockMu.Unlock()
		return nil, nil
	})
	register("tweaks.list", func(json.RawMessage) (any, error) {
		mockMu.Lock()
		defer mockMu.Unlock()
		var out []TweakView
		for _, t := range mockTweakList {
			v := TweakView{ID: t.id, Group: t.group, Name: t.name, Desc: t.desc, Note: t.note, Admin: t.admin, Rec: t.rec, On: mockTweaks[t.id], Details: []string{`HKCU\Software\Example › Value = 0`}}
			if t.id == "power" {
				v.Status = "Now: Balanced"
				if v.On {
					v.Status = "Now: High performance"
				}
			}
			if t.id == "animations" && !v.On {
				v.Partial = true
			}
			_, v.Undo = mockTweaks[t.id]
			if t.id == "gamedvr" {
				v.Undo = false
			}
			out = append(out, v)
		}
		return out, nil
	})
	do := func(args json.RawMessage, on bool) (any, error) {
		var a struct {
			IDs []string `json:"ids"`
		}
		json.Unmarshal(args, &a)
		time.Sleep(600 * time.Millisecond)
		mockMu.Lock()
		defer mockMu.Unlock()
		res := []map[string]any{}
		for _, id := range a.IDs {
			var t mockTweak
			for _, x := range mockTweakList {
				if x.id == id {
					t = x
				}
			}
			if t.admin && !isAdmin() {
				res = append(res, map[string]any{"id": id, "name": t.name, "ok": false, "error": errNeedAdmin.Error()})
				continue
			}
			mockTweaks[id] = on
			res = append(res, map[string]any{"id": id, "name": t.name, "ok": true})
		}
		return res, nil
	}
	register("tweaks.apply", func(a json.RawMessage) (any, error) { return do(a, true) })
	register("tweaks.revert", func(a json.RawMessage) (any, error) { return do(a, false) })
	register("health", func(json.RawMessage) (any, error) {
		time.Sleep(900 * time.Millisecond)
		f := func(v float64) *float64 { return &v }
		h := HealthRaw{OS: "Microsoft Windows 11 Pro", Build: "26100", DisplayVersion: "24H2", CPU: "Intel(R) Core(TM) i7-1165G7 @ 2.80GHz", Cores: 4, Threads: 8,
			RamSticks: 1, RamSpeed: 3200, SystemDisk: "SAMSUNG MZVLB512HBJQ",
			Disks:   []DiskInfo{{"SAMSUNG MZVLB512HBJQ", "SSD", "NVMe", "Healthy", 512 * 1e9, f(12), f(44)}},
			GPUs:    []GPUInfo{{"Intel(R) Iris(R) Xe Graphics", "31.0.101.2111", "2023-04-11"}},
			Battery: true, Trim: "NTFS DisableDeleteNotify = 0  (Allows TRIM operations to be sent to the storage device)", RebootPending: true, PageFileMB: 4096, FastStartup: 1,
			RamTotal: 16 * gb, RamAvail: 3 * gb, CommitTotal: 26 * gb, CommitUsed: 19 * gb, UptimeHours: 273.6, SysDrive: `C:\`, DriveFree: 41 * gb, DriveTotal: 476 * gb,
			PowerPlan: "Balanced", PowerGUID: "381b4222-f694-41f0-9685-ff5bb260df2e", Admin: isAdmin(), TrimKnown: true}
		return buildHealth(h), nil
	})
	register("undo.all", func(json.RawMessage) (any, error) {
		mockMu.Lock()
		defer mockMu.Unlock()
		n := len(mockStart)
		for k := range mockTweaks {
			if k != "gamedvr" {
				delete(mockTweaks, k)
				n++
			}
		}
		mockStart = map[string]bool{}
		return UndoReport{Restored: n, Failed: []string{}}, nil
	})
}
