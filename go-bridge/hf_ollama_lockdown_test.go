package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// strictAdminConfigOpenWebUI behaves like upstream OpenWebUI: the admin
// config POST needs every field of the config object and answers 422 to a
// partial body, leaving the stored config unchanged.
type strictAdminConfigOpenWebUI struct {
	mu         sync.Mutex
	rejectPost bool
	config     map[string]any
}

func newStrictAdminConfigOpenWebUI() *strictAdminConfigOpenWebUI {
	return &strictAdminConfigOpenWebUI{config: map[string]any{
		"SHOW_ADMIN_DETAILS":       true,
		"WEBUI_URL":                "http://owui.example.invalid",
		"ENABLE_SIGNUP":            true,
		"ENABLE_API_KEY":           true,
		"DEFAULT_USER_ROLE":        "user",
		"JWT_EXPIRES_IN":           "-1",
		"ENABLE_COMMUNITY_SHARING": true,
	}}
}

func (f *strictAdminConfigOpenWebUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/v1/auths/signin":
		_, _ = w.Write([]byte(`{"token":"owui-session"}`))
	case r.URL.Path == "/api/v1/auths/admin/config" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(f.config)
	case r.URL.Path == "/api/v1/auths/admin/config" && r.Method == http.MethodPost:
		f.saveConfig(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *strictAdminConfigOpenWebUI) saveConfig(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	for key := range f.config {
		if _, ok := body[key]; !ok || f.rejectPost {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"detail":[{"msg":"Field required"}]}`))
			return
		}
	}
	f.config = body
	_ = json.NewEncoder(w).Encode(f.config)
}

func newLockdownTestBridge(t *testing.T, fake http.Handler) (*Bridge, *url.URL) {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:          base.Host,
		OllamaPort:        base.Port(),
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "fake-" + "pw",
	})
	return bridge, base
}

func healthLockdownField(t *testing.T, bridge *Bridge) any {
	t.Helper()
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var health map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	return health["openwebui_locked"]
}

func TestOpenWebUILockdownSendsTheFullAdminConfig(t *testing.T) {
	fake := newStrictAdminConfigOpenWebUI()
	bridge, base := newLockdownTestBridge(t, fake)
	if _, err := bridge.openWebUIToken(context.Background(), base); err != nil {
		t.Fatalf("sign-in failed: %v", err)
	}
	fake.mu.Lock()
	signup, role, webuiURL := fake.config["ENABLE_SIGNUP"], fake.config["DEFAULT_USER_ROLE"], fake.config["WEBUI_URL"]
	fake.mu.Unlock()
	if signup != false || role != "pending" {
		t.Fatalf("ENABLE_SIGNUP=%v DEFAULT_USER_ROLE=%v; want sign-ups off and new users pending", signup, role)
	}
	if webuiURL != "http://owui.example.invalid" {
		t.Fatalf("WEBUI_URL = %v; the other admin settings must be kept", webuiURL)
	}
	if got := healthLockdownField(t, bridge); got != true {
		t.Fatalf("/health openwebui_locked = %v, want true", got)
	}
}

func TestOpenWebUILockdownFailureIsReported(t *testing.T) {
	fake := newStrictAdminConfigOpenWebUI()
	fake.rejectPost = true
	bridge, base := newLockdownTestBridge(t, fake)
	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token != "owui-session" {
		t.Fatalf("token=%q err=%v; a failed lockdown must not break the session", token, err)
	}
	if got := healthLockdownField(t, bridge); got != false {
		t.Fatalf("/health openwebui_locked = %v, want false after a refused config", got)
	}
}
