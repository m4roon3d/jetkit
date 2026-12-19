package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

//go:embed ui.html
var uiFS embed.FS

func uiHTML() string {
	b, _ := uiFS.ReadFile("ui.html")
	return string(b)
}

func nowUnix() int64 { return time.Now().Unix() }

// Browser fallback: a local server that only our own page (same host + secret token) can call.
func runServer() {
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		showError("Jetkit could not start: " + err.Error())
		return
	}
	addr := ln.Addr().String()
	url := fmt.Sprintf("http://%s/?t=%s", addr, token)
	var lastPing atomic.Int64
	lastPing.Store(time.Now().UnixNano())

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr || r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(uiHTML()))
	})
	mux.HandleFunc("/api/call", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr || r.Header.Get("X-Token") != token || r.Method != http.MethodPost {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		lastPing.Store(time.Now().UnixNano())
		var req struct {
			Method string          `json:"method"`
			Args   json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if req.Method == "quit" {
			w.Write([]byte(`{"ok":true}`))
			go func() { time.Sleep(200 * time.Millisecond); os.Exit(0) }()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(runCall(req.Method, req.Args))
	})

	fmt.Println("Jetkit " + version + " — open this address in your browser:\n  " + url)
	if f := os.Getenv("JETKIT_URL_FILE"); f != "" { // used by the smoke test
		os.WriteFile(f, []byte(url), 0o600)
	}
	if os.Getenv("JETKIT_NO_BROWSER") == "" {
		go func() { time.Sleep(300 * time.Millisecond); openURL(url) }()
	}
	// The page pings every 20 s; quit a few minutes after the tab is gone.
	go func() {
		for {
			time.Sleep(20 * time.Second)
			if time.Since(time.Unix(0, lastPing.Load())) > 3*time.Minute && changeMu.TryLock() {
				os.Exit(0)
			}
		}
	}()
	http.Serve(ln, mux)
}
