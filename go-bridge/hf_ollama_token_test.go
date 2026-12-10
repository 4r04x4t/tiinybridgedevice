package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// expiringOpenWebUI accepts only the session token of its latest sign-in and
// answers every other token with refuseStatus, like a restarted OpenWebUI.
type expiringOpenWebUI struct {
	mu           sync.Mutex
	refuseStatus int
	signIns      int
	refused      int
	served       int
}

func (f *expiringOpenWebUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/v1/auths/signin" {
		f.signIns++
		_, _ = w.Write([]byte(`{"token":"fresh-session"}`))
		return
	}
	if r.URL.Path == "/api/v1/auths/admin/config" {
		_, _ = w.Write([]byte(`{}`))
		return
	}
	if r.Header.Get("Authorization") != "Bearer fresh-session" {
		f.refused++
		w.WriteHeader(f.refuseStatus)
		_, _ = w.Write([]byte(`{"detail":"Not authenticated"}`))
		return
	}
	f.served++
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/ollama/api/tags" {
		_, _ = w.Write([]byte(`{"models":[{"name":"hf.co/o/m:Q4_K_M"}]}`))
		return
	}
	_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
}

func newExpiredSessionBridge(t *testing.T, refuseStatus int) (*Bridge, *expiringOpenWebUI) {
	t.Helper()
	fake := &expiringOpenWebUI{refuseStatus: refuseStatus}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:          base.Host,
		OllamaPort:        base.Port(),
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "placeholder-password",
	})
	bridge.owuiSessionToken = "expired-session"
	return bridge, fake
}

func TestOpenWebUIRequestSignsInAgainAfterRefusedToken(t *testing.T) {
	for _, refuseStatus := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		bridge, fake := newExpiredSessionBridge(t, refuseStatus)
		rec := httptest.NewRecorder()
		bridge.handleRouterHFOllamaModels(rec, httptest.NewRequest(http.MethodGet, "/router/hf/ollama/models", nil))

		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hf.co/o/m") {
			t.Fatalf("refusal %d: status = %d body = %s; want the model list after one fresh sign-in", refuseStatus, rec.Code, rec.Body.String())
		}
		if fake.signIns != 1 || fake.refused != 1 || fake.served != 1 {
			t.Fatalf("refusal %d: signIns=%d refused=%d served=%d; want exactly one retry", refuseStatus, fake.signIns, fake.refused, fake.served)
		}
	}
}

func TestOpenWebUIRequestReplaysBodyOnRetry(t *testing.T) {
	bridge, fake := newExpiredSessionBridge(t, http.StatusUnauthorized)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/router/hf/ollama/delete", strings.NewReader(`{"model":"hf.co/o/m:Q4_K_M"}`))
	bridge.handleRouterHFOllamaDelete(rec, req)
	if rec.Code != http.StatusOK || fake.served != 1 {
		t.Fatalf("status = %d served = %d body = %s", rec.Code, fake.served, rec.Body.String())
	}
}

// A token that OpenWebUI keeps refusing must not cause a retry loop.
func TestOpenWebUIRequestRetriesOnlyOnce(t *testing.T) {
	bridge, fake := newExpiredSessionBridge(t, http.StatusUnauthorized)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if r.URL.Path == "/api/v1/auths/signin" {
			fake.signIns++
			_, _ = w.Write([]byte(`{"token":"also-refused"}`))
			return
		}
		if r.URL.Path == "/api/v1/auths/admin/config" {
			return
		}
		fake.refused++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	bridge.deviceURL = base
	bridge.cfg.OllamaPort = base.Port()

	rec := httptest.NewRecorder()
	bridge.handleRouterHFOllamaModels(rec, httptest.NewRequest(http.MethodGet, "/router/hf/ollama/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want the upstream 401", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"error":{`) {
		t.Fatalf("error reply is not in the OpenAI shape: %s", rec.Body.String())
	}
	if fake.refused != 2 {
		t.Fatalf("upstream requests = %d, want the original and one retry", fake.refused)
	}
}

func TestChatProxySignsInAgainAfterRefusedOpenWebUIToken(t *testing.T) {
	bridge, fake := newExpiredSessionBridge(t, http.StatusUnauthorized)
	body := `{"model":"hf.co/o/m:Q4_K_M","messages":[{"role":"user","content":"hi"}]}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s; want 200 after one fresh sign-in", rec.Code, rec.Body.String())
	}
	if fake.signIns != 1 || fake.refused != 1 || fake.served != 1 {
		t.Fatalf("signIns=%d refused=%d served=%d; want exactly one retry", fake.signIns, fake.refused, fake.served)
	}
}
