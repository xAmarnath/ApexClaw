package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodeBuddyLoginRefreshAndChat(t *testing.T) {
	refreshes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://www.workbuddy.ai" || r.Header.Get("X-Domain") != "www.workbuddy.ai" {
			t.Error("request did not use the global service headers")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/plugin/auth/state":
			fmt.Fprint(w, `{"code":0,"data":{"state":"test-state-123","authUrl":"https://www.workbuddy.ai/login?state=test-state-123"}}`)
		case "/v2/plugin/auth/token":
			fmt.Fprint(w, `{"code":0,"data":{"accessToken":"expired-access","refreshToken":"private-refresh","expiresAt":1}}`)
		case "/v2/plugin/login/account":
			fmt.Fprint(w, `{"code":0,"data":{"uid":"new-account","nickname":"New account"}}`)
		case "/v2/plugin/auth/token/refresh":
			refreshes++
			if r.Header.Get("X-Refresh-Token") != "private-refresh" {
				t.Error("refresh credential missing")
			}
			fmt.Fprint(w, `{"code":0,"data":{"accessToken":"fresh-access","expiresIn":3600}}`)
		case "/v2/chat/completions":
			if r.Header.Get("X-Refresh-Token") != "" {
				t.Error("refresh credential leaked to chat")
			}
			if r.Header.Get("Authorization") != "Bearer fresh-access" {
				t.Error("chat did not use refreshed token")
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["model"] != CodeBuddyModel {
				t.Errorf("wrong model: %v", body["model"])
			}
			schemas, ok := body["tools"].([]any)
			if !ok || len(schemas) != 1 || body["tool_choice"] != "auto" {
				t.Errorf("missing native schemas or tool choice: %#v", body)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	previous := codeBuddy
	codeBuddy = &codeBuddyStore{base: upstream.URL, http: upstream.Client(), path: filepath.Join(t.TempDir(), "account.json"), pending: make(map[string]codeBuddyLogin)}
	t.Cleanup(func() { codeBuddy = previous })
	login, err := codeBuddy.startLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done, err := codeBuddy.pollLogin(context.Background(), login["state"].(string))
	if err != nil || !done {
		t.Fatalf("login failed: %v", err)
	}
	resetSettingsForCodeBuddyTest(t)
	SetProvider("codebuddy")
	ctx := WithCodeBuddyTools(context.Background(), []map[string]any{{
		"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}},
	}})
	reply, err := New().Send(ctx, "GLM-4.7", []Message{{Role: "user", Content: "ping"}})
	if err != nil || reply.Content != "OK" {
		t.Fatalf("chat: %#v %v", reply, err)
	}
	if refreshes != 1 {
		t.Fatalf("refreshes: %d", refreshes)
	}
	saved, err := codeBuddy.load()
	if err != nil || saved.Refresh != "private-refresh" {
		t.Fatal("refresh token was not retained")
	}
}

func resetSettingsForCodeBuddyTest(t *testing.T) {
	t.Helper()
	oldSettings, oldFile := appSettings, settingsFile
	appSettings = nil
	settingsFile = filepath.Join(t.TempDir(), "settings.json")
	t.Cleanup(func() { appSettings = oldSettings; settingsFile = oldFile })
	t.Setenv("AI_PROVIDER", "codebuddy")
}

func TestProviderSettingsDoNotDeadlock(t *testing.T) {
	resetSettingsForCodeBuddyTest(t)
	done := make(chan struct{})
	go func() {
		SetProvider("codebuddy")
		SetProviderModel("codebuddy", CodeBuddyModel)
		UpdateProviderSettings("codebuddy", func(ps *ProviderSettings) { ps.MaxTokens = 2048 })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("provider settings deadlocked")
	}
	data, err := os.ReadFile(settingsFile)
	if err != nil || !strings.Contains(string(data), "codebuddy") {
		t.Fatal("settings not saved")
	}
}

func TestCodeBuddyRejectsIncompleteStreams(t *testing.T) {
	for _, body := range []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: [DONE]\n",
		"data: {\"error\":{\"message\":\"denied\"}}\n",
		`{"code":6004,"message":"quota"}`,
		"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n",
	} {
		if _, err := collectCodeBuddyStream(strings.NewReader(body)); err == nil {
			t.Errorf("accepted incomplete/error stream: %s", body)
		}
	}
}

func TestCodeBuddyLoginRejectsUntrustedURL(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"state":"test-state-123","authUrl":"https://tencent.com.evil.example/login"}}`)
	}))
	defer upstream.Close()
	s := &codeBuddyStore{base: upstream.URL, http: upstream.Client(), pending: make(map[string]codeBuddyLogin)}
	if _, err := s.startLogin(context.Background()); err == nil {
		t.Fatal("accepted untrusted login host")
	}
}

func TestCodeBuddySetupBlocksCrossOrigin(t *testing.T) {
	r := httptest.NewRequest("POST", "http://127.0.0.1:8788/api/codebuddy/login/start", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	LoopbackCodeBuddyHandler(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-origin accepted: %d", w.Code)
	}
}
