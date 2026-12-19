package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type DiskInfo struct {
	Name   string   `json:"Name"`
	Media  string   `json:"Media"`
	Bus    string   `json:"Bus"`
	Health string   `json:"Health"`
	Size   uint64   `json:"Size"`
	Wear   *float64 `json:"Wear"`
	Temp   *float64 `json:"Temp"`
}

type GPUInfo struct {
	Name   string `json:"Name"`
	Driver string `json:"Driver"`
	Date   string `json:"Date"`
}

type HealthRaw struct {
	OS             string     `json:"OS"`
	Build          string     `json:"Build"`
	Version        string     `json:"Version"`
	DisplayVersion string     `json:"DisplayVersion"`
	CPU            string     `json:"CPU"`
	Cores          int        `json:"Cores"`
	Threads        int        `json:"Threads"`
	RamSticks      int        `json:"RamSticks"`
	RamSpeed       int        `json:"RamSpeed"`
	Disks          []DiskInfo `json:"Disks"`
	SystemDisk     string     `json:"SystemDisk"`
	GPUs           []GPUInfo  `json:"GPUs"`
	Battery        bool       `json:"Battery"`
	Trim           string     `json:"Trim"`
	RebootPending  bool       `json:"RebootPending"`
	PageFileMB     int        `json:"PageFileMB"`
	FastStartup    int        `json:"FastStartup"`

	RamTotal    uint64  `json:"-"`
	RamAvail    uint64  `json:"-"`
	CommitTotal uint64  `json:"-"`
	CommitUsed  uint64  `json:"-"`
	UptimeHours float64 `json:"-"`
	SysDrive    string  `json:"-"`
	DriveFree   uint64  `json:"-"`
	DriveTotal  uint64  `json:"-"`
	PowerPlan   string  `json:"-"`
	PowerGUID   string  `json:"-"`
	Admin       bool    `json:"-"`
	TrimKnown   bool    `json:"-"`
	Error       string  `json:"-"`
}

type SpecRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Health struct {
	Score  int       `json:"score"`
	Specs  []SpecRow `json:"specs"`
	Checks []Finding `json:"checks"`
	Error  string    `json:"error,omitempty"`
}

func buildHealth(h HealthRaw) Health {
	out := Health{Error: h.Error}
	add := func(level, title, detail, fix, action string) {
		out.Checks = append(out.Checks, Finding{level, title, detail, fix, action})
	}
	ramGB := float64(h.RamTotal) / gb

	// --- Specs
	osName := strings.TrimPrefix(h.OS, "Microsoft ")
	if h.DisplayVersion != "" {
		osName += " " + h.DisplayVersion
	}
	if h.Build != "" {
		osName += " (build " + h.Build + ")"
	}
	spec := func(l, v string) {
		if strings.TrimSpace(v) != "" {
			out.Specs = append(out.Specs, SpecRow{l, v})
		}
	}
	spec("Windows", osName)
	if h.CPU != "" {
		spec("Processor", fmt.Sprintf("%s · %d cores / %d threads", h.CPU, h.Cores, h.Threads))
	}
	ram := hb(h.RamTotal)
	if h.RamSticks > 0 {
		ram += fmt.Sprintf(" · %d stick(s)", h.RamSticks)
	}
	if h.RamSpeed > 0 {
		ram += fmt.Sprintf(" · %d MT/s", h.RamSpeed)
	}
	spec("Memory", ram)
	for _, d := range h.Disks {
		v := fmt.Sprintf("%s · %s %s · %s", d.Name, d.Media, d.Bus, hb(d.Size))
		if d.Temp != nil && *d.Temp > 0 {
			v += fmt.Sprintf(" · %.0f °C", *d.Temp)
		}
		spec("Disk", v)
	}
	for _, g := range h.GPUs {
		spec("Graphics", fmt.Sprintf("%s · driver %s (%s)", g.Name, g.Driver, g.Date))
	}
	spec("Power plan", h.PowerPlan)
	spec("Uptime", fmt.Sprintf("%.1f days", h.UptimeHours/24))

	// --- Checks
	switch {
	case h.RamTotal == 0:
	case ramGB < 7.5:
		add("bad", fmt.Sprintf("Only %s of RAM", hb(h.RamTotal)), "Windows 11 with a browser open already needs about 6–8 GB.", "Adding RAM is the biggest upgrade for this PC (16 GB is comfortable).", "")
	case ramGB < 15:
		add("warn", fmt.Sprintf("%s of RAM", hb(h.RamTotal)), "Enough for everyday use, tight for Docker, IDEs and many browser tabs together.", "16 GB or more if you run dev tools or VMs.", "")
	default:
		add("ok", fmt.Sprintf("%s of RAM", hb(h.RamTotal)), "Plenty for most work.", "", "")
	}
	if h.RamSticks == 1 && ramGB >= 4 {
		add("info", "RAM is in single-channel mode", "One memory stick means half the memory bandwidth, which slows integrated graphics and heavy workloads.", "A matching second stick doubles bandwidth.", "")
	}

	var sys *DiskInfo
	for i := range h.Disks {
		if h.SystemDisk != "" && h.Disks[i].Name == h.SystemDisk {
			sys = &h.Disks[i]
		}
	}
	if sys == nil && len(h.Disks) == 1 {
		sys = &h.Disks[0]
	}
	if sys != nil {
		switch {
		case strings.EqualFold(sys.Media, "HDD"):
			add("bad", "Windows is on a hard drive (HDD)", sys.Name+" is a spinning disk. Boot, app launches and updates are 5–10× slower than on an SSD.", "Moving Windows to an SSD is the single biggest speed upgrade you can make.", "")
		case strings.EqualFold(sys.Media, "SSD"):
			add("ok", "Windows is on an SSD", sys.Name+" ("+sys.Bus+").", "", "")
		}
	}
	for _, d := range h.Disks {
		if d.Health != "" && !strings.EqualFold(d.Health, "Healthy") {
			add("bad", d.Name+" reports “"+d.Health+"”", "Windows thinks this disk may be failing.", "Back up your files now and plan to replace the disk.", "")
		}
		if d.Wear != nil && *d.Wear >= 80 {
			add("warn", fmt.Sprintf("%s is %.0f%% worn", d.Name, *d.Wear), "SSDs slow down and eventually fail near the end of their life.", "Back up and plan a replacement.", "")
		}
		if d.Temp != nil && *d.Temp >= 70 {
			add("warn", fmt.Sprintf("%s is running hot (%.0f °C)", d.Name, *d.Temp), "Hot SSDs throttle and get slower.", "Improve airflow or add a heatsink.", "")
		}
	}
	if len(h.Disks) > 0 && sys != nil && h.Disks[0].Wear == nil && !h.Admin {
		add("info", "Disk wear and temperature need administrator", "Windows only shares these with administrator apps.", "Restart Jetkit as administrator to see them.", "elevate")
	}

	if h.DriveTotal > 0 {
		pct := 100 * float64(h.DriveFree) / float64(h.DriveTotal)
		msg := fmt.Sprintf("%s free of %s (%.0f%%)", hb(h.DriveFree), hb(h.DriveTotal), pct)
		switch {
		case pct < 10 || h.DriveFree < 15*gb:
			add("bad", "Low space on "+h.SysDrive, msg, "Free space with Sweepkit or Storage Sense. Windows slows down when the system drive is nearly full.", "open:settings-storage")
		case pct < 20:
			add("warn", "Space is getting tight on "+h.SysDrive, msg, "Keep at least 15–20% free.", "open:settings-storage")
		default:
			add("ok", "Enough free space on "+h.SysDrive, msg, "", "")
		}
	}

	if h.TrimKnown {
		if strings.Contains(h.Trim, "NTFS DisableDeleteNotify = 1") {
			add("bad", "TRIM is turned off", "Without TRIM, SSDs get slower over time.", "Run in an administrator terminal: fsutil behavior set DisableDeleteNotify 0", "")
		} else {
			add("ok", "TRIM is on", "Your SSD can keep itself fast.", "", "")
		}
	}

	if h.UptimeHours >= 24*7 {
		add("warn", fmt.Sprintf("Not restarted for %.0f days", h.UptimeHours/24), "Shutting down with Fast Startup on keeps the same session, so it doesn't count as a restart.", "Use Restart, not Shut down, at least once a week.", "")
	}
	if h.RebootPending {
		add("warn", "A restart is waiting to finish updates", "Updates are half-installed until you restart, and they can keep using CPU and disk.", "Restart when convenient.", "open:settings-update")
	}

	if b, err := strconv.Atoi(h.Build); err == nil && b > 0 && b < 22000 {
		add("warn", "Windows 10", "Microsoft ended Windows 10 support in October 2025, so it gets no more feature or regular security updates.", "Upgrade to Windows 11 if this PC supports it.", "open:settings-update")
	}

	for _, g := range h.GPUs {
		low := strings.ToLower(g.Name)
		if strings.Contains(low, "basic display") || strings.Contains(low, "basic render") {
			add("bad", "No graphics driver installed", g.Name+" means Windows is drawing the screen without a real driver, which is slow.", "Install the driver from your PC or graphics-card maker.", "open:settings-update")
			continue
		}
		if t, err := time.Parse("2006-01-02", g.Date); err == nil {
			months := int(time.Since(t).Hours() / 24 / 30)
			if months >= 18 {
				add("warn", fmt.Sprintf("Graphics driver is %d months old", months), g.Name+" driver "+g.Driver+" from "+g.Date+".", "Get the latest driver from NVIDIA, AMD, Intel or your laptop maker.", "")
			}
		}
	}

	switch {
	case h.PowerGUID == guidSaverID:
		add("bad", "Power saver plan is on", "The CPU is held back to save power.", "Turn on “High performance power plan” in Tuning.", "tab:tune")
	case h.Battery && h.PowerPlan != "":
		add("info", "Laptop power plan: "+h.PowerPlan, "On battery, Windows also limits speed through the Power mode slider.", "Plug in and set Power mode to Best performance when you need full speed.", "open:settings-power")
	}

	if h.PageFileMB == 0 && h.RamTotal > 0 && ramGB < 32 && h.Error == "" {
		add("warn", "The page file is turned off", "Without it, apps crash instead of slowing down when memory runs out.", "Set it back to “System managed” in Advanced system settings › Performance.", "")
	}
	if h.CommitTotal > 0 && float64(h.CommitUsed)/float64(h.CommitTotal) > 0.85 {
		add("warn", "Memory is nearly fully committed", fmt.Sprintf("%s of %s committed.", hb(h.CommitUsed), hb(h.CommitTotal)), "Close heavy apps; if this is normal for you, add RAM.", "tab:slow")
	}

	// Score: start at 100, take off for problems.
	score := 100
	for _, c := range out.Checks {
		switch c.Level {
		case "bad":
			score -= 18
		case "warn":
			score -= 7
		}
	}
	if score < 5 {
		score = 5
	}
	out.Score = score
	order := map[string]int{"bad": 0, "warn": 1, "info": 2, "ok": 3}
	for i := 1; i < len(out.Checks); i++ { // stable insertion sort by level
		for j := i; j > 0 && order[out.Checks[j].Level] < order[out.Checks[j-1].Level]; j-- {
			out.Checks[j], out.Checks[j-1] = out.Checks[j-1], out.Checks[j]
		}
	}
	return out
}

const guidSaverID = "a1841308-3541-4fab-bc81-f71556f20b4a"
