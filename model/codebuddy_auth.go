package model

// CodeBuddy's CLI device-login protocol is adapted from Buddy2api (MIT).
// See third_party/Buddy2api-LICENSE.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const CodeBuddyModel = "deepseek-v4.1-flash"
const codeBuddyOrigin = "https://www.workbuddy.ai"
const codeBuddyUA = "CLI/2.109.2 CodeBuddy/2.109.2"

type codeBuddyAccount struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Access     string `json:"access_token"`
	Refresh    string `json:"refresh_token"`
	Expires    int64  `json:"expires_at"`
	Enterprise string `json:"enterprise_id,omitempty"`
}

type codeBuddyLogin struct {
	Created time.Time
	Done    bool
}

type codeBuddyStore struct {
	mu      sync.Mutex
	path    string
	base    string
	http    *http.Client
	pending map[string]codeBuddyLogin
}

var codeBuddy = &codeBuddyStore{
	base:    codeBuddyOrigin,
	http:    &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	pending: make(map[string]codeBuddyLogin),
}

func (s *codeBuddyStore) accountPath() (string, error) {
	if s.path != "" {
		return s.path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".apexclaw", "codebuddy", "account-global.json"), nil
}

func (s *codeBuddyStore) load() (codeBuddyAccount, error) {
	var a codeBuddyAccount
	path, err := s.accountPath()
	if err != nil {
		return a, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return a, fmt.Errorf("CODEBUDDY: run apexclaw --codebuddy-login first")
	}
	err = json.Unmarshal(data, &a)
	if err != nil || a.Access == "" || a.UID == "" {
		return a, fmt.Errorf("CODEBUDDY: invalid saved account; sign in again")
	}
	return a, nil
}

func (s *codeBuddyStore) save(a codeBuddyAccount) error {
	path, err := s.accountPath()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".account-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func codeBuddyHeaders(a codeBuddyAccount) http.Header {
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	h.Set("User-Agent", codeBuddyUA)
	h.Set("Origin", codeBuddyOrigin)
	h.Set("Referer", codeBuddyOrigin+"/")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-Product", "SaaS")
	h.Set("X-Domain", "www.workbuddy.ai")
	if a.Access != "" {
		h.Set("Authorization", "Bearer "+a.Access)
	}
	if a.UID != "" {
		h.Set("X-User-Id", a.UID)
	}
	if a.Enterprise != "" {
		h.Set("X-Enterprise-Id", a.Enterprise)
		h.Set("X-Tenant-Id", a.Enterprise)
	} else {
		h.Set("X-No-Enterprise-Id", "1")
	}
	return h
}

func (s *codeBuddyStore) exchange(ctx context.Context, method, path string, headers http.Header) (map[string]any, error) {
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewBufferString("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header = headers
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CODEBUDDY: upstream connection failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CODEBUDDY upstream %d", resp.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("CODEBUDDY: invalid upstream response")
	}
	if code := payload["code"]; code != nil && fmt.Sprint(code) != "0" {
		return nil, fmt.Errorf("CODEBUDDY: upstream code %v", code)
	}
	if data, ok := payload["data"].(map[string]any); ok {
		return data, nil
	}
	return payload, nil
}

func cbString(data map[string]any, key string) string {
	v, _ := data[key].(string)
	return strings.TrimSpace(v)
}

func cbExpiry(data map[string]any, fallback int64) int64 {
	if value := data["expiresAt"]; value != nil {
		text := fmt.Sprint(value)
		if n, err := strconv.ParseFloat(text, 64); err == nil && n > 0 {
			if n < 1e11 {
				n *= 1000
			}
			return int64(n)
		}
		if t, err := time.Parse(time.RFC3339, text); err == nil {
			return t.UnixMilli()
		}
	}
	if seconds, err := strconv.ParseFloat(fmt.Sprint(data["expiresIn"]), 64); err == nil && seconds > 0 {
		return time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()
	}
	return fallback
}

var cbStatePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,256}$`)
var cbUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *codeBuddyStore) startLogin(ctx context.Context) (map[string]any, error) {
	data, err := s.exchange(ctx, http.MethodPost, "/v2/plugin/auth/state?platform=CLI", codeBuddyHeaders(codeBuddyAccount{}))
	if err != nil {
		return nil, err
	}
	state, rawURL := cbString(data, "state"), cbString(data, "authUrl")
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil, fmt.Errorf("CODEBUDDY: invalid sign-in URL")
	}
	host := strings.ToLower(u.Hostname())
	allowed := false
	for _, domain := range []string{"workbuddy.ai"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			allowed = true
		}
	}
	if !allowed || !cbStatePattern.MatchString(state) {
		return nil, fmt.Errorf("CODEBUDDY: rejected sign-in response")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, login := range s.pending {
		if time.Since(login.Created) > 10*time.Minute {
			delete(s.pending, key)
		}
	}
	if len(s.pending) >= 16 {
		return nil, fmt.Errorf("CODEBUDDY: too many pending sign-ins; try again later")
	}
	s.pending[state] = codeBuddyLogin{Created: time.Now()}
	return map[string]any{"state": state, "url": rawURL}, nil
}

func (s *codeBuddyStore) pollLogin(ctx context.Context, state string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	login, ok := s.pending[state]
	if !ok || time.Since(login.Created) > 10*time.Minute {
		delete(s.pending, state)
		return false, fmt.Errorf("CODEBUDDY: sign-in expired; start again")
	}
	if login.Done {
		return true, nil
	}
	data, err := s.exchange(ctx, http.MethodGet, "/v2/plugin/auth/token?state="+url.QueryEscape(state), codeBuddyHeaders(codeBuddyAccount{}))
	// A pending authorization commonly returns a non-zero upstream code.
	if err != nil {
		return false, nil
	}
	if cbString(data, "accessToken") == "" {
		return false, nil
	}
	a := codeBuddyAccount{Access: cbString(data, "accessToken"), Refresh: cbString(data, "refreshToken"), Expires: cbExpiry(data, 0)}
	info, err := s.exchange(ctx, http.MethodGet, "/v2/plugin/login/account?state="+url.QueryEscape(state), codeBuddyHeaders(a))
	if err != nil {
		return false, err
	}
	if nested, ok := info["account"].(map[string]any); ok {
		info = nested
	}
	a.UID, a.Name, a.Enterprise = cbString(info, "uid"), cbString(info, "nickname"), cbString(info, "enterpriseId")
	if !cbUIDPattern.MatchString(a.UID) {
		return false, fmt.Errorf("CODEBUDDY: invalid account ID")
	}
	if err := s.save(a); err != nil {
		return false, err
	}
	login.Done = true
	s.pending[state] = login
	return true, nil
}

func (s *codeBuddyStore) account(ctx context.Context, force bool) (codeBuddyAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.load()
	if err != nil {
		return a, err
	}
	if !force && (a.Expires == 0 || a.Expires > time.Now().Add(time.Minute).UnixMilli()) {
		return a, nil
	}
	if a.Refresh == "" {
		return a, fmt.Errorf("CODEBUDDY: session expired; sign in again")
	}
	headers := codeBuddyHeaders(a)
	headers.Set("X-Refresh-Token", a.Refresh)
	headers.Set("X-Auth-Refresh-Source", "plugin")
	data, err := s.exchange(ctx, http.MethodPost, "/v2/plugin/auth/token/refresh", headers)
	if err != nil {
		return a, err
	}
	if cbString(data, "accessToken") == "" {
		return a, fmt.Errorf("CODEBUDDY: refresh rejected; sign in again")
	}
	a.Access = cbString(data, "accessToken")
	if refresh := cbString(data, "refreshToken"); refresh != "" {
		a.Refresh = refresh
	}
	a.Expires = cbExpiry(data, 0)
	return a, s.save(a)
}

func CodeBuddyConnected() bool {
	codeBuddy.mu.Lock()
	defer codeBuddy.mu.Unlock()
	_, err := codeBuddy.load()
	return err == nil
}

func (s *codeBuddyStore) models(ctx context.Context) ([]map[string]any, error) {
	a, err := s.account(ctx, false)
	if err != nil {
		return nil, err
	}
	data, err := s.exchange(ctx, http.MethodGet, "/v2/enterprises/personal/models", codeBuddyHeaders(a))
	if err != nil {
		return nil, err
	}
	rows, ok := data["models"].([]any)
	if !ok {
		return nil, fmt.Errorf("CODEBUDDY: invalid model list")
	}
	models := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if m, ok := row.(map[string]any); ok && cbString(m, "id") != "" {
			models = append(models, map[string]any{"id": m["id"], "name": m["name"]})
		}
	}
	return models, nil
}
