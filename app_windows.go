//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var nativeWindow bool

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	procMessageBox = user32.NewProc("MessageBoxW")
)

func showError(msg string) {
	t, _ := windows.UTF16PtrFromString("Jetkit")
	m, _ := windows.UTF16PtrFromString(msg)
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

// webView2Installed checks the registry keys the WebView2 runtime installer writes.
func webView2Installed() bool {
	const id = `{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	keys := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + id},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + id},
		{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\` + id},
	}
	for _, k := range keys {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		v, _, err := key.GetStringValue("pv")
		key.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return true
		}
	}
	return false
}

func runWindow() bool {
	if !webView2Installed() {
		return false
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  filepath.Join(dataDir(), "webview"),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "Jetkit" + adminSuffix(),
			Width:  1200,
			Height: 840,
			Center: true,
			IconId: 2, // RT_GROUP_ICON id from rsrc_windows_*.syso (manifest is 1)
		},
	})
	if w == nil {
		return false
	}
	nativeWindow = true
	defer w.Destroy()

	// Calls run in the background so the window never freezes; the result is
	// handed back to the page with window.__jkDone(id, result).
	w.Bind("jkStart", func(id int, method string, args json.RawMessage) error {
		if method == "quit" {
			w.Dispatch(func() { w.Terminate() })
			return nil
		}
		go func() {
			res := runCall(method, args)
			b, err := json.Marshal(res)
			if err != nil {
				b, _ = json.Marshal(apiResult{Error: err.Error()})
			}
			w.Dispatch(func() { w.Eval("window.__jkDone(" + strconv.Itoa(id) + "," + string(b) + ")") })
		}()
		return nil
	})
	w.SetHtml(uiHTML())
	w.Run()
	return true
}

func adminSuffix() string {
	if isAdmin() {
		return " (Administrator)"
	}
	return ""
}

func openURL(u string) {
	exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

// relaunchAsAdmin starts a new elevated copy of Jetkit (UAC prompt) and quits this one.
func relaunchAsAdmin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	cwd, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err := windows.ShellExecute(0, verb, file, nil, cwd, windows.SW_SHOWNORMAL); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("the administrator prompt was cancelled")
		}
		return err
	}
	go func() { time.Sleep(300 * time.Millisecond); os.Exit(0) }()
	return nil
}

// ---- running helper processes without flashing console windows -------------

const createNoWindow = 0x08000000

func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

func run(name string, args ...string) (string, error) {
	var out, errb bytes.Buffer
	cmd := hidden(exec.Command(name, args...))
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg != "" {
			return out.String(), fmt.Errorf("%s", firstLine(msg))
		}
	}
	return out.String(), err
}

// ps runs a PowerShell script and returns its stdout. Scripts emit JSON.
func ps(script string) ([]byte, error) {
	pre := "$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.Encoding]::UTF8;"
	var out, errb bytes.Buffer
	cmd := hidden(exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", pre+script))
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.Bytes(), errors.New(cleanPSError(msg))
	}
	return bytes.TrimPrefix(out.Bytes(), []byte("\xef\xbb\xbf")), nil
}

func cleanPSError(s string) string {
	s = firstLine(s)
	if strings.Contains(strings.ToLower(s), "access is denied") || strings.Contains(s, "0x80070005") || strings.Contains(strings.ToLower(s), "access denied") {
		return errNeedAdmin.Error()
	}
	return s
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// psQuote makes a single-quoted PowerShell string literal.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func registerPlatform() {
	register("elevate", func(json.RawMessage) (any, error) { return nil, relaunchAsAdmin() })
	register("open", func(args json.RawMessage) (any, error) {
		var a struct {
			Target string `json:"target"`
		}
		json.Unmarshal(args, &a)
		// Only Windows Settings pages and a few known tools may be opened.
		allowed := map[string][]string{
			"settings-power":    {"ms-settings:powersleep"},
			"settings-startup":  {"ms-settings:startupapps"},
			"settings-storage":  {"ms-settings:storagesense"},
			"settings-update":   {"ms-settings:windowsupdate"},
			"settings-bgapps":   {"ms-settings:appsfeatures"},
			"settings-visual":   {"ms-settings:easeofaccess-visualeffects"},
			"settings-defender": {"windowsdefender://threatsettings"},
			"taskmgr":           {"taskmgr.exe"},
			"resmon":            {"resmon.exe"},
		}
		t, ok := allowed[a.Target]
		if !ok {
			return nil, errors.New("not allowed")
		}
		if strings.HasSuffix(t[0], ".exe") {
			return nil, exec.Command(t[0]).Start()
		}
		openURL(t[0])
		return nil, nil
	})
	register("restorepoint", func(json.RawMessage) (any, error) {
		if !isAdmin() {
			return nil, errNeedAdmin
		}
		changeMu.Lock()
		defer changeMu.Unlock()
		// Windows allows one restore point per 24 h by default; lift that for this call only.
		_, err := ps(`
$k='HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SystemRestore'
$old=(Get-ItemProperty $k -Name SystemRestorePointCreationFrequency -ErrorAction SilentlyContinue).SystemRestorePointCreationFrequency
Set-ItemProperty $k -Name SystemRestorePointCreationFrequency -Value 0 -Type DWord
try { Enable-ComputerRestore -Drive "$env:SystemDrive\" -ErrorAction SilentlyContinue; Checkpoint-Computer -Description 'Before Jetkit tuning' -RestorePointType MODIFY_SETTINGS }
finally { if ($null -eq $old) { Remove-ItemProperty $k -Name SystemRestorePointCreationFrequency -ErrorAction SilentlyContinue } else { Set-ItemProperty $k -Name SystemRestorePointCreationFrequency -Value $old -Type DWord } }
'{"ok":true}'`)
		if err != nil {
			return nil, fmt.Errorf("restore point failed: %v (System Protection may be off for this drive)", err)
		}
		return map[string]bool{"ok": true}, nil
	})
	registerSnapshot()
	registerStartup()
	registerTweaks()
	registerHealth()
}

func restoreEntry(e UndoEntry) error {
	switch e.Kind {
	case "reg":
		return restoreReg(e)
	case "svc":
		return restoreSvc(e)
	case "power":
		return restorePower(e)
	case "spi":
		return restoreSPI(e)
	case "startapp":
		return restoreStartApp(e)
	case "task":
		return restoreTask(e)
	}
	return fmt.Errorf("unknown change type %q", e.Kind)
}
