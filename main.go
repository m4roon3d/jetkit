// Jetkit — make Windows feel fast again.
// Startup manager, "why is it slow right now?", one-click tuning with undo, and health checks.
//
// The UI is ui.html. On Windows it runs in its own WebView2 window and calls Go
// directly. If WebView2 is missing (or JETKIT_BROWSER=1), it falls back to a
// browser tab served from 127.0.0.1 with a per-run secret token.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
)

const version = "0.1.1"

// Handler runs one API call. args is the raw JSON object sent by the page.
type Handler func(args json.RawMessage) (any, error)

var api = map[string]Handler{}

func register(name string, h Handler) { api[name] = h }

// Changes to the system are made one at a time, so two clicks can't race each other.
var changeMu sync.Mutex

func callAPI(method string, args json.RawMessage) (res any, err error) {
	h, ok := api[method]
	if !ok {
		return nil, fmt.Errorf("unknown action %q", method)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("something went wrong: %v", r)
		}
	}()
	return h(args)
}

// apiResult is what the page receives for every call.
type apiResult struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func runCall(method string, args json.RawMessage) apiResult {
	res, err := callAPI(method, args)
	if err != nil {
		return apiResult{OK: false, Error: err.Error()}
	}
	return apiResult{OK: true, Data: res}
}

func dataDir() string {
	base, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
	if err != nil {
		base = os.TempDir()
	}
	d := filepath.Join(base, "Jetkit")
	os.MkdirAll(d, 0o755)
	return d
}

func main() {
	registerCommon()
	registerPlatform()

	if os.Getenv("JETKIT_BROWSER") == "" && runWindow() {
		return
	}
	runServer()
}

func registerCommon() {
	register("info", func(json.RawMessage) (any, error) {
		return map[string]any{
			"version":  version,
			"os":       runtime.GOOS,
			"admin":    isAdmin(),
			"native":   nativeWindow,
			"undoable": len(loadUndo().Entries),
			"mock":     runtime.GOOS != "windows",
		}, nil
	})
	register("undo.list", func(json.RawMessage) (any, error) {
		u := loadUndo()
		out := make([]UndoEntry, 0, len(u.Entries))
		for _, e := range u.Entries {
			out = append(out, e)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
		return out, nil
	})
	register("undo.all", func(json.RawMessage) (any, error) {
		changeMu.Lock()
		defer changeMu.Unlock()
		return undoAll(), nil
	})
}

// ---- Undo store -------------------------------------------------------------
//
// The first time Jetkit changes a setting, it records what was there before.
// Undo puts that original value back. Later changes to the same setting keep
// the first record, so undo always returns to how things were before Jetkit.

type UndoEntry struct {
	Key   string          `json:"key"`   // e.g. "reg:HKCU\...\Name", "svc:WSearch", "power"
	Kind  string          `json:"kind"`  // reg, svc, power, spi, startapp, task
	Label string          `json:"label"` // human description
	Time  int64           `json:"time"`
	Prev  json.RawMessage `json:"prev"` // kind-specific original value
}

type UndoFile struct {
	Entries map[string]UndoEntry `json:"entries"`
}

var undoMu sync.Mutex

func undoPath() string { return filepath.Join(dataDir(), "undo.json") }

func loadUndo() *UndoFile {
	undoMu.Lock()
	defer undoMu.Unlock()
	u := &UndoFile{Entries: map[string]UndoEntry{}}
	if b, err := os.ReadFile(undoPath()); err == nil {
		json.Unmarshal(b, u)
		if u.Entries == nil {
			u.Entries = map[string]UndoEntry{}
		}
	}
	return u
}

func saveUndo(u *UndoFile) error {
	undoMu.Lock()
	defer undoMu.Unlock()
	b, _ := json.MarshalIndent(u, "", "  ")
	tmp := undoPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, undoPath())
}

// remember stores the original value for key, unless one is already stored.
func remember(key, kind, label string, prev any) error {
	u := loadUndo()
	if _, ok := u.Entries[key]; ok {
		return nil
	}
	b, err := json.Marshal(prev)
	if err != nil {
		return err
	}
	u.Entries[key] = UndoEntry{Key: key, Kind: kind, Label: label, Time: nowUnix(), Prev: b}
	return saveUndo(u)
}

func forget(key string) {
	u := loadUndo()
	if _, ok := u.Entries[key]; ok {
		delete(u.Entries, key)
		saveUndo(u)
	}
}

func lookupUndo(key string) (UndoEntry, bool) {
	e, ok := loadUndo().Entries[key]
	return e, ok
}

type UndoReport struct {
	Restored int      `json:"restored"`
	Failed   []string `json:"failed"`
}

func undoAll() UndoReport {
	rep := UndoReport{Failed: []string{}}
	for _, e := range loadUndo().Entries {
		if err := restoreEntry(e); err != nil {
			rep.Failed = append(rep.Failed, e.Label+": "+err.Error())
			continue
		}
		forget(e.Key)
		rep.Restored++
	}
	return rep
}

var errNeedAdmin = errors.New("needs administrator — use “Restart as administrator” at the top")
