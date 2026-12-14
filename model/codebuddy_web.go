package model

import (
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
)

//go:embed codebuddy.html
var codeBuddyPage []byte

// CodeBuddyHandler is mounted behind ApexClaw's normal web authentication.
// The setup-only listener instead wraps it with LoopbackCodeBuddyHandler.
func CodeBuddyHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path == "/codebuddy" || r.URL.Path == "/" {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", 405)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(codeBuddyPage)
		return
	}
	if r.Method == http.MethodPost {
		origin, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || origin.Host != r.Host || (origin.Scheme != "http" && origin.Scheme != "https") {
			http.Error(w, "Cross-origin request rejected", 403)
			return
		}
	}
	var result any
	var err error
	switch r.Method + " " + r.URL.Path {
	case "GET /api/codebuddy/status":
		codeBuddy.mu.Lock()
		a, loadErr := codeBuddy.load()
		codeBuddy.mu.Unlock()
		result = map[string]any{"connected": loadErr == nil, "name": a.Name, "model": CodeBuddyModel}
	case "POST /api/codebuddy/login/start":
		result, err = codeBuddy.startLogin(r.Context())
	case "GET /api/codebuddy/login/poll":
		var done bool
		done, err = codeBuddy.pollLogin(r.Context(), r.URL.Query().Get("state"))
		result = map[string]any{"done": done}
	case "POST /api/codebuddy/models":
		var rows []map[string]any
		rows, err = codeBuddy.models(r.Context())
		available := false
		for _, row := range rows {
			if row["id"] == CodeBuddyModel {
				available = true
			}
		}
		result = map[string]any{"available": available, "models": rows}
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		result = map[string]string{"detail": err.Error()}
	}
	json.NewEncoder(w).Encode(result)
}

func LoopbackCodeBuddyHandler(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	urlHost := r.URL.Hostname()
	if urlHost == "" {
		urlHost = r.Host
		if h, _, e := net.SplitHostPort(r.Host); e == nil {
			urlHost = h
		}
	}
	if err != nil || ip == nil || !ip.IsLoopback() || (urlHost != "localhost" && urlHost != "127.0.0.1" && urlHost != "::1") || strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		http.Error(w, "Open setup from localhost", 403)
		return
	}
	CodeBuddyHandler(w, r)
}
