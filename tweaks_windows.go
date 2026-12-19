//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// A Tweak is a set of settings that are either all "on" (tuned) or not.
// Undo restores what each setting was before Jetkit first changed it.
type Tweak struct {
	ID     string
	Group  string
	Name   string
	Desc   string
	Note   string // trade-off the person should know about
	Admin  bool
	Rec    bool // part of "Apply recommended"
	Regs   []regSet
	Svcs   []svcSet
	SPIs   []spiSet
	Custom *customTweak
}

type regSet struct {
	Root, Path, Name string
	Type             uint32 // registry.DWORD or registry.SZ
	Num              uint64
	Str              string
}

type svcSet struct {
	Name string
	Mode string // manual / disabled
	Stop bool
}

type spiSet struct {
	Get, Set uint32
	Want     bool
}

type customTweak struct {
	State func() (bool, string)
	Apply func() (string, error)
	Key   string // undo key
}

const (
	cdm     = `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`
	advKey  = `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`
	desktop = `Control Panel\Desktop`
)

func dw(root, path, name string, v uint64) regSet {
	return regSet{root, path, name, registry.DWORD, v, ""}
}
func sz(root, path, name, v string) regSet {
	return regSet{root, path, name, registry.SZ, 0, v}
}

func tweaks() []Tweak {
	return []Tweak{
		{
			ID: "power", Group: "Power", Rec: true,
			Name: "High performance power plan",
			Desc: "Keeps the CPU at full speed instead of slowing it down to save power. The biggest single speed-up on many PCs.",
			Note: "On a laptop running on battery, the battery drains faster.",
			Custom: &customTweak{Key: "power",
				State: func() (bool, string) {
					s, err := activeScheme()
					if err != nil {
						return false, ""
					}
					return isFastScheme(s), "Now: " + s.Name
				},
				Apply: applyPower,
			},
		},
		{
			ID: "animations", Group: "Visual effects", Rec: true,
			Name: "Turn off animations",
			Desc: "Windows open, close, minimise and switch instantly instead of fading and sliding.",
			Note: "Some changes show after you sign out and back in.",
			Regs: []regSet{
				sz("HKCU", desktop+`\WindowMetrics`, "MinAnimate", "0"),
				dw("HKCU", advKey, "TaskbarAnimations", 0),
				dw("HKCU", `Software\Microsoft\Windows\DWM`, "EnableAeroPeek", 0),
			},
			SPIs: []spiSet{{spiGetClientAreaAnimation, spiSetClientAreaAnimation, false}},
		},
		{
			ID: "transparency", Group: "Visual effects", Rec: true,
			Name: "Turn off transparency",
			Desc: "Solid taskbar, Start menu and windows. Saves GPU work, which helps most on laptops with built-in graphics.",
			Regs: []regSet{dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "EnableTransparency", 0)},
		},
		{
			ID: "menudelay", Group: "Visual effects", Rec: true,
			Name: "Faster menus",
			Desc: "Sub-menus open after 50 ms instead of 400 ms.",
			Note: "Shows after you sign out and back in.",
			Regs: []regSet{sz("HKCU", desktop, "MenuShowDelay", "50")},
		},
		{
			ID: "bgapps", Group: "Background activity", Rec: true,
			Name: "Stop Store apps running in the background",
			Desc: "Store apps (Mail, Photos, Xbox and so on) only run when you open them.",
			Note: "Those apps won't show live notifications while closed. On recent Windows 11 builds this is also set per app in Settings › Apps.",
			Regs: []regSet{
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\BackgroundAccessApplications`, "GlobalUserDisabled", 1),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\Search`, "BackgroundAppGlobalToggle", 0),
			},
		},
		{
			ID: "startdelay", Group: "Background activity", Rec: true,
			Name: "Remove the startup-app delay",
			Desc: "Windows normally waits about 10 seconds after sign-in before launching startup apps. This launches them straight away.",
			Note: "Best on an SSD. On an old hard drive, leave this off.",
			Regs: []regSet{dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\Explorer\Serialize`, "StartupDelayInMSec", 0)},
		},
		{
			ID: "gamedvr", Group: "Background activity", Rec: true,
			Name: "Turn off Game Bar background recording",
			Desc: "Stops Xbox Game Bar from capturing gameplay in the background. Game Mode stays on.",
			Regs: []regSet{
				dw("HKCU", `System\GameConfigStore`, "GameDVR_Enabled", 0),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\GameDVR`, "AppCaptureEnabled", 0),
			},
		},
		{
			ID: "widgets", Group: "Background activity", Admin: true, Rec: true,
			Name: "Turn off Widgets and the news feed",
			Desc: "Removes the Widgets board (Windows 11) or News and interests (Windows 10), and the web processes that keep it updated.",
			Regs: []regSet{
				dw("HKLM", `SOFTWARE\Policies\Microsoft\Dsh`, "AllowNewsAndInterests", 0),
				dw("HKLM", `SOFTWARE\Policies\Microsoft\Windows\Windows Feeds`, "EnableFeeds", 0),
			},
		},
		{
			ID: "tips", Group: "Tips, ads and telemetry", Rec: true,
			Name: "Turn off tips, suggestions and ads",
			Desc: "No suggested apps in Start, no ‘tips and tricks’ pop-ups, no silently installed promoted apps, no ads in File Explorer.",
			Regs: []regSet{
				dw("HKCU", cdm, "SubscribedContent-338388Enabled", 0),
				dw("HKCU", cdm, "SubscribedContent-338389Enabled", 0),
				dw("HKCU", cdm, "SubscribedContent-353694Enabled", 0),
				dw("HKCU", cdm, "SubscribedContent-353696Enabled", 0),
				dw("HKCU", cdm, "SystemPaneSuggestionsEnabled", 0),
				dw("HKCU", cdm, "SilentInstalledAppsEnabled", 0),
				dw("HKCU", cdm, "SoftLandingEnabled", 0),
				dw("HKCU", advKey, "ShowSyncProviderNotifications", 0),
				dw("HKCU", advKey, "Start_IrisRecommendations", 0),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\UserProfileEngagement`, "ScoobeSystemSettingEnabled", 0),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\AdvertisingInfo`, "Enabled", 0),
			},
		},
		{
			ID: "telemetry", Group: "Tips, ads and telemetry", Admin: true, Rec: true,
			Name: "Reduce telemetry",
			Desc: "Stops the Connected User Experiences and Telemetry service and asks Windows to send only the minimum diagnostic data.",
			Note: "Windows Home and Pro keep sending ‘required’ diagnostic data; Enterprise and Education can turn it off fully.",
			Regs: []regSet{
				dw("HKLM", `SOFTWARE\Policies\Microsoft\Windows\DataCollection`, "AllowTelemetry", 0),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\Privacy`, "TailoredExperiencesWithDiagnosticDataEnabled", 0),
			},
			Svcs: []svcSet{{"DiagTrack", "disabled", true}, {"dmwappushservice", "disabled", true}},
		},
		{
			ID: "websearch", Group: "Search", Admin: true, Rec: true,
			Name: "Turn off web results in Start search",
			Desc: "Start search looks only on your PC instead of also asking Bing, so results appear faster.",
			Regs: []regSet{
				dw("HKCU", `Software\Policies\Microsoft\Windows\Explorer`, "DisableSearchBoxSuggestions", 1),
				dw("HKCU", `Software\Microsoft\Windows\CurrentVersion\Search`, "BingSearchEnabled", 0),
			},
		},
		{
			ID: "indexing", Group: "Search", Admin: true,
			Name: "Turn off search indexing",
			Desc: "Stops Windows Search from constantly reading your files in the background. Searching apps and settings still works.",
			Note: "Searching inside files, Outlook mail and File Explorer gets slower. Leave this on if you rely on those.",
			Svcs: []svcSet{{"WSearch", "disabled", true}},
		},
	}
}

func tweakState(t Tweak) TweakView {
	v := TweakView{ID: t.ID, Group: t.Group, Name: t.Name, Desc: t.Desc, Note: t.Note, Admin: t.Admin, Rec: t.Rec, Details: []string{}}
	total, on := 0, 0
	undo := loadUndo().Entries
	for _, r := range t.Regs {
		total++
		cur, err := readReg(r.Root, r.Path, r.Name)
		if err == nil && cur.Exists && ((r.Type == registry.SZ && cur.Str == r.Str) || (r.Type == registry.DWORD && cur.Num == r.Num)) {
			on++
		}
		if _, ok := undo[regKeyName(r.Root, r.Path, r.Name)]; ok {
			v.Undo = true
		}
		val := fmt.Sprint(r.Num)
		if r.Type == registry.SZ {
			val = `"` + r.Str + `"`
		}
		v.Details = append(v.Details, fmt.Sprintf(`%s\%s › %s = %s`, r.Root, r.Path, r.Name, val))
	}
	for _, s := range t.Svcs {
		mode, exists, _ := serviceMode(s.Name)
		if !exists {
			continue
		}
		total++
		if mode == s.Mode {
			on++
		}
		if _, ok := undo["svc:"+s.Name]; ok {
			v.Undo = true
		}
		v.Details = append(v.Details, fmt.Sprintf("Service %s → %s (now %s)", s.Name, s.Mode, mode))
	}
	for _, s := range t.SPIs {
		total++
		if cur, err := spiGetBool(s.Get); err == nil && cur == s.Want {
			on++
		}
		if _, ok := undo[fmt.Sprintf("spi:%#x", s.Set)]; ok {
			v.Undo = true
		}
		v.Details = append(v.Details, "Settings › Accessibility › Visual effects › Animation effects: off")
	}
	if t.Custom != nil {
		total++
		ok, st := t.Custom.State()
		if ok {
			on++
		}
		v.Status = st
		if _, ok := undo[t.Custom.Key]; ok {
			v.Undo = true
		}
	}
	v.On = total > 0 && on == total
	v.Partial = on > 0 && on < total
	return v
}

func needsAdmin(t Tweak) bool {
	if t.Admin {
		return true
	}
	for _, r := range t.Regs {
		if r.Root == "HKLM" {
			return true
		}
	}
	return len(t.Svcs) > 0
}

func applyTweak(t Tweak) (string, error) {
	if needsAdmin(t) && !isAdmin() {
		return "", errNeedAdmin
	}
	for _, r := range t.Regs {
		cur, err := readReg(r.Root, r.Path, r.Name)
		if err != nil {
			return "", err
		}
		if err := remember(regKeyName(r.Root, r.Path, r.Name), "reg", t.Name, cur); err != nil {
			return "", err
		}
		want := regPrev{Root: r.Root, Path: r.Path, Name: r.Name, Exists: true, Type: r.Type, Num: r.Num, Str: r.Str}
		if err := writeReg(want); err != nil {
			return "", err
		}
	}
	for _, s := range t.SPIs {
		cur, err := spiGetBool(s.Get)
		if err != nil {
			return "", err
		}
		if err := remember(fmt.Sprintf("spi:%#x", s.Set), "spi", t.Name, spiPrev{Set: s.Set, On: cur}); err != nil {
			return "", err
		}
		if err := spiSetBool(s.Set, s.Want); err != nil {
			return "", err
		}
	}
	for _, s := range t.Svcs {
		if err := changeService(s.Name, t.Name+" ("+s.Name+")", s.Mode, s.Stop); err != nil {
			return "", fmt.Errorf("%s: %w", s.Name, err)
		}
	}
	if t.Custom != nil {
		return t.Custom.Apply()
	}
	return "", nil
}

func revertTweak(t Tweak) error {
	var keys []string
	for _, r := range t.Regs {
		keys = append(keys, regKeyName(r.Root, r.Path, r.Name))
	}
	for _, s := range t.SPIs {
		keys = append(keys, fmt.Sprintf("spi:%#x", s.Set))
	}
	for _, s := range t.Svcs {
		keys = append(keys, "svc:"+s.Name)
	}
	if t.Custom != nil {
		keys = append(keys, t.Custom.Key)
	}
	var errs []string
	found := 0
	for _, k := range keys {
		e, ok := lookupUndo(k)
		if !ok {
			continue
		}
		found++
		if err := restoreEntry(e); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		forget(k)
	}
	if found == 0 {
		return fmt.Errorf("Jetkit didn't change this, so there's nothing to undo")
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

type tweakResult struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Note  string `json:"note,omitempty"`
}

func registerTweaks() {
	register("tweaks.list", func(json.RawMessage) (any, error) {
		var out []TweakView
		for _, t := range tweaks() {
			out = append(out, tweakState(t))
		}
		return out, nil
	})
	do := func(args json.RawMessage, revert bool) (any, error) {
		var a struct {
			IDs []string `json:"ids"`
		}
		json.Unmarshal(args, &a)
		want := map[string]bool{}
		for _, id := range a.IDs {
			want[id] = true
		}
		changeMu.Lock()
		defer changeMu.Unlock()
		res := []tweakResult{}
		for _, t := range tweaks() {
			if !want[t.ID] {
				continue
			}
			r := tweakResult{ID: t.ID, Name: t.Name}
			var err error
			if revert {
				err = revertTweak(t)
			} else {
				r.Note, err = applyTweak(t)
			}
			if err != nil {
				r.Error = err.Error()
			} else {
				r.OK = true
			}
			res = append(res, r)
		}
		broadcastSettingChange()
		return res, nil
	}
	register("tweaks.apply", func(a json.RawMessage) (any, error) { return do(a, false) })
	register("tweaks.revert", func(a json.RawMessage) (any, error) { return do(a, true) })
}

// broadcastSettingChange tells Explorer and other apps to re-read settings,
// so many changes show without signing out.
func broadcastSettingChange() {
	p, _ := syscallUTF16("ImmersiveColorSet")
	procSendMessageTimeout.Call(0xFFFF, 0x001A, 0, uintptr(p), 0x0002, 1000, 0)
	p2, _ := syscallUTF16("Policy")
	procSendMessageTimeout.Call(0xFFFF, 0x001A, 0, uintptr(p2), 0x0002, 1000, 0)
}

var procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
