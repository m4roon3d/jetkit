//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// ---- Registry ----------------------------------------------------------------

func rootKey(name string) (registry.Key, error) {
	switch name {
	case "HKCU":
		return registry.CURRENT_USER, nil
	case "HKLM":
		return registry.LOCAL_MACHINE, nil
	}
	return 0, fmt.Errorf("unknown root %s", name)
}

// regPrev is the saved original state of one registry value.
type regPrev struct {
	Root   string `json:"root"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	Exists bool   `json:"exists"`
	Type   uint32 `json:"type"`
	Str    string `json:"str,omitempty"`
	Num    uint64 `json:"num,omitempty"`
	Bin    []byte `json:"bin,omitempty"`
}

func regKeyName(root, path, name string) string { return "reg:" + root + `\` + path + `\` + name }

func readReg(root, path, name string) (regPrev, error) {
	p := regPrev{Root: root, Path: path, Name: name}
	rk, err := rootKey(root)
	if err != nil {
		return p, err
	}
	k, err := registry.OpenKey(rk, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return p, nil
		}
		return p, err
	}
	defer k.Close()
	_, typ, err := k.GetValue(name, nil)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return p, nil
		}
		return p, err
	}
	p.Exists, p.Type = true, typ
	switch typ {
	case registry.SZ, registry.EXPAND_SZ:
		p.Str, _, err = k.GetStringValue(name)
	case registry.DWORD, registry.QWORD:
		p.Num, _, err = k.GetIntegerValue(name)
	case registry.BINARY:
		p.Bin, _, err = k.GetBinaryValue(name)
	default:
		// Jetkit only ever changes text, number and binary values. Anything else
		// can't be saved for undo, so refuse rather than risk losing it.
		err = fmt.Errorf("%s has an unexpected value type, so Jetkit won't change it", name)
	}
	return p, err
}

func writeReg(p regPrev) error {
	rk, err := rootKey(p.Root)
	if err != nil {
		return err
	}
	if !p.Exists {
		k, err := registry.OpenKey(rk, p.Path, registry.SET_VALUE|registry.WOW64_64KEY)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return regErr(err)
		}
		defer k.Close()
		if err := k.DeleteValue(p.Name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return regErr(err)
		}
		return nil
	}
	k, _, err := registry.CreateKey(rk, p.Path, registry.SET_VALUE|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return regErr(err)
	}
	defer k.Close()
	switch p.Type {
	case registry.SZ:
		err = k.SetStringValue(p.Name, p.Str)
	case registry.EXPAND_SZ:
		err = k.SetExpandStringValue(p.Name, p.Str)
	case registry.DWORD:
		err = k.SetDWordValue(p.Name, uint32(p.Num))
	case registry.QWORD:
		err = k.SetQWordValue(p.Name, p.Num)
	case registry.BINARY:
		err = k.SetBinaryValue(p.Name, p.Bin)
	default:
		err = fmt.Errorf("unsupported value type %d", p.Type)
	}
	return regErr(err)
}

func regErr(err error) error {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return errNeedAdmin
	}
	return err
}

func restoreReg(e UndoEntry) error {
	var p regPrev
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	return writeReg(p)
}

// ---- Services ----------------------------------------------------------------

func openSCM(write bool) (*mgr.Mgr, error) {
	access := uint32(windows.SC_MANAGER_CONNECT | windows.SC_MANAGER_ENUMERATE_SERVICE)
	h, err := windows.OpenSCManager(nil, nil, access)
	if err != nil {
		return nil, err
	}
	return &mgr.Mgr{Handle: h}, nil
}

func openService(m *mgr.Mgr, name string, write bool) (*mgr.Service, error) {
	access := uint32(windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS)
	if write {
		access |= windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_STOP | windows.SERVICE_START
	}
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.OpenService(m.Handle, n, access)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, errNeedAdmin
		}
		return nil, err
	}
	return &mgr.Service{Name: name, Handle: h}, nil
}

// Start modes as shown to people: auto, delayed, manual, disabled.
func startMode(c mgr.Config) string {
	switch c.StartType {
	case mgr.StartAutomatic:
		if c.DelayedAutoStart {
			return "delayed"
		}
		return "auto"
	case mgr.StartManual:
		return "manual"
	case mgr.StartDisabled:
		return "disabled"
	}
	return "system"
}

type svcPrev struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
}

func serviceMode(name string) (string, bool, error) {
	m, err := openSCM(false)
	if err != nil {
		return "", false, err
	}
	defer windows.CloseServiceHandle(m.Handle)
	s, err := openService(m, name, false)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return "", false, nil
		}
		return "", false, err
	}
	defer s.Close()
	c, err := s.Config()
	if err != nil {
		return "", true, err
	}
	return startMode(c), true, nil
}

// setServiceMode changes a service's start mode; stop=true also stops it now.
func setServiceMode(name, mode string, stop bool) error {
	if !isAdmin() {
		return errNeedAdmin
	}
	m, err := openSCM(true)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(m.Handle)
	s, err := openService(m, name, true)
	if err != nil {
		return err
	}
	defer s.Close()
	var start uint32
	delayed := false
	switch mode {
	case "auto":
		start = windows.SERVICE_AUTO_START
	case "delayed":
		start, delayed = windows.SERVICE_AUTO_START, true
	case "manual":
		start = windows.SERVICE_DEMAND_START
	case "disabled":
		start = windows.SERVICE_DISABLED
	default:
		return fmt.Errorf("unknown start mode %q", mode)
	}
	// Change only the start type; every other setting stays exactly as it is.
	const noChange = windows.SERVICE_NO_CHANGE
	err = windows.ChangeServiceConfig(s.Handle, noChange, start, noChange, nil, nil, nil, nil, nil, nil, nil)
	if err == nil && start == windows.SERVICE_AUTO_START {
		d := windows.SERVICE_DELAYED_AUTO_START_INFO{}
		if delayed {
			d.IsDelayedAutoStartUp = 1
		}
		err = windows.ChangeServiceConfig2(s.Handle, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&d)))
	}
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return errors.New("Windows protects this service and won't let it be changed")
		}
		return err
	}
	if stop {
		if st, err := s.Query(); err == nil && st.State == svc.Running {
			s.Control(svc.Stop)
			for i := 0; i < 20; i++ {
				time.Sleep(250 * time.Millisecond)
				if st, err := s.Query(); err != nil || st.State == svc.Stopped {
					break
				}
			}
		}
	}
	return nil
}

func changeService(name, label, mode string, stop bool) error {
	cur, exists, err := serviceMode(name)
	if err != nil {
		return err
	}
	if !exists {
		return nil // not on this edition of Windows
	}
	if !isAdmin() {
		return errNeedAdmin
	}
	if err := remember("svc:"+name, "svc", label, svcPrev{Name: name, Mode: cur}); err != nil {
		return err
	}
	return setServiceMode(name, mode, stop)
}

func restoreSvc(e UndoEntry) error {
	var p svcPrev
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	if p.Mode == "system" || p.Mode == "" {
		return nil
	}
	if err := setServiceMode(p.Name, p.Mode, false); err != nil {
		return err
	}
	// Start it again if it is meant to run automatically.
	if p.Mode == "auto" || p.Mode == "delayed" {
		if m, err := openSCM(true); err == nil {
			if s, err := openService(m, p.Name, true); err == nil {
				s.Start()
				s.Close()
			}
			windows.CloseServiceHandle(m.Handle)
		}
	}
	return nil
}

// ---- SystemParametersInfo (live UI settings) --------------------------------

var procSPI = user32.NewProc("SystemParametersInfoW")

const (
	spiGetClientAreaAnimation = 0x1042
	spiSetClientAreaAnimation = 0x1043
	spifUpdateIniSendChange   = 0x01 | 0x02
)

type spiPrev struct {
	Set uint32 `json:"set"`
	On  bool   `json:"on"`
}

func spiGetBool(get uint32) (bool, error) {
	var v int32
	r, _, err := procSPI.Call(uintptr(get), 0, uintptr(unsafe.Pointer(&v)), 0)
	if r == 0 {
		return false, err
	}
	return v != 0, nil
}

func spiSetBool(set uint32, on bool) error {
	var v uintptr
	if on {
		v = 1
	}
	// For these SPI_SET* actions the value is passed in pvParam directly.
	r, _, err := procSPI.Call(uintptr(set), 0, v, spifUpdateIniSendChange)
	if r == 0 {
		return err
	}
	return nil
}

func restoreSPI(e UndoEntry) error {
	var p spiPrev
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	return spiSetBool(p.Set, p.On)
}

// ---- Power plan --------------------------------------------------------------

const (
	guidHighPerf = "8c5e7fda-e8bf-4a96-9a85-cf09c8d17a5d"
	guidUltimate = "e9a42b02-d5df-448d-aa00-03f14749eb61"
	guidSaver    = "a1841308-3541-4fab-bc81-f71556f20b4a"
	guidBalanced = "381b4222-f694-41f0-9685-ff5bb260df2e"
)

type powerScheme struct {
	GUID string `json:"guid"`
	Name string `json:"name"`
}

func activeScheme() (powerScheme, error) {
	out, err := run("powercfg", "/getactivescheme")
	if err != nil {
		return powerScheme{}, err
	}
	return parseScheme(out), nil
}

func parseScheme(line string) powerScheme {
	// "Power Scheme GUID: 381b4222-...  (Balanced)" — the label is localized, the GUID isn't.
	var s powerScheme
	for _, f := range strings.Fields(line) {
		if len(f) == 36 && strings.Count(f, "-") == 4 {
			s.GUID = strings.ToLower(f)
			break
		}
	}
	if i, j := strings.LastIndex(line, "("), strings.LastIndex(line, ")"); i >= 0 && j > i {
		s.Name = strings.TrimSpace(line[i+1 : j])
	}
	return s
}

func listSchemes() []powerScheme {
	out, err := run("powercfg", "/list")
	if err != nil {
		return nil
	}
	var res []powerScheme
	for _, l := range strings.Split(out, "\n") {
		if s := parseScheme(l); s.GUID != "" {
			res = append(res, s)
		}
	}
	return res
}

func isFastScheme(s powerScheme) bool {
	n := strings.ToLower(s.Name)
	return s.GUID == guidHighPerf || s.GUID == guidUltimate ||
		strings.Contains(n, "ultimate") || strings.Contains(n, "high performance") || strings.Contains(n, "jetkit")
}

func applyPower() (string, error) {
	cur, err := activeScheme()
	if err != nil {
		return "", err
	}
	if isFastScheme(cur) {
		return "", nil
	}
	if err := remember("power", "power", "Power plan ("+cur.Name+")", cur); err != nil {
		return "", err
	}
	// 1. An existing High performance / Ultimate plan.
	for _, s := range listSchemes() {
		if isFastScheme(s) {
			if _, err := run("powercfg", "/setactive", s.GUID); err == nil {
				return "", nil
			}
		}
	}
	// 2. Built-in High performance (hidden on some PCs).
	if _, err := run("powercfg", "/setactive", guidHighPerf); err == nil {
		return "", nil
	}
	// 3. Create a copy of the Ultimate / High performance template.
	for _, tpl := range []string{guidUltimate, guidHighPerf} {
		out, err := run("powercfg", "-duplicatescheme", tpl)
		if err != nil {
			continue
		}
		if s := parseScheme(out); s.GUID != "" {
			run("powercfg", "-changename", s.GUID, "Jetkit High performance")
			if _, err := run("powercfg", "/setactive", s.GUID); err == nil {
				return "", nil
			}
		}
	}
	forget("power")
	return "", errors.New("this PC only offers the Balanced plan (common on modern laptops). In Settings › System › Power, set Power mode to “Best performance” instead")
}

func restorePower(e UndoEntry) error {
	var p powerScheme
	if err := json.Unmarshal(e.Prev, &p); err != nil {
		return err
	}
	if p.GUID == "" {
		return nil
	}
	_, err := run("powercfg", "/setactive", p.GUID)
	return err
}
