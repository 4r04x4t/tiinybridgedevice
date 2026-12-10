package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// authRecorder remembers the Authorization headers of the chat requests sent
// to the wrapped fake. Sign-in requests are left out: what they carry is a
// separate question from which token authenticates the chat itself.
type authRecorder struct {
	mu      sync.Mutex
	headers []string
	next    http.Handler
}

func (a *authRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/chat/completions") {
		a.mu.Lock()
		a.headers = append(a.headers, r.Header.Get("Authorization"))
		a.mu.Unlock()
	}
	a.next.ServeHTTP(w, r)
}

func (a *authRecorder) sawHeader(value string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, header := range a.headers {
		if header == value {
			return true
		}
	}
	return false
}

const agentTestDeviceToken = "fake-" + "device"

func newAgentOpenWebUIBridge(t *testing.T, withCred bool) (*Bridge, *expiringOpenWebUI, *authRecorder) {
	t.Helper()
	fake := &expiringOpenWebUI{refuseStatus: http.StatusUnauthorized}
	recorder := &authRecorder{next: fake}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	cfg := Config{DeviceIP: base.Host, OllamaPort: base.Port()}
	if withCred {
		cfg.OpenWebUIEmail = "owui-test@example.invalid"
		cfg.OpenWebUIPassword = "fake-" + "pw"
	}
	bridge := newRouteTestBridge(t, cfg)
	bridge.auth.Set(agentTestDeviceToken)
	return bridge, fake, recorder
}

func TestAgentRunOnHFModelSignsInToOpenWebUI(t *testing.T) {
	bridge, fake, recorder := newAgentOpenWebUIBridge(t, true)
	trace, err := bridge.runAgentLoop(context.Background(), "hfagent", "hello", "hf.co/o/m:Q4_K_M", "", nil)
	if err != nil || trace.Status != "completed" {
		t.Fatalf("status=%s err=%v trace err=%q; want a completed run", trace.Status, err, trace.Error)
	}
	if fake.signIns != 1 || fake.served != 1 {
		t.Fatalf("signIns=%d served=%d; want one sign-in and one served chat", fake.signIns, fake.served)
	}
	if recorder.sawHeader("Bearer " + agentTestDeviceToken) {
		t.Fatal("the Tiiny device token was sent to OpenWebUI")
	}
}

func TestAgentRunOnHFModelSignsInAgainAfterRefusedToken(t *testing.T) {
	bridge, fake, _ := newAgentOpenWebUIBridge(t, true)
	bridge.owuiSessionToken = "expired-session"
	trace, _ := bridge.runAgentLoop(context.Background(), "hfagent", "hello", "hf.co/o/m:Q4_K_M", "", nil)
	if trace.Status != "completed" {
		t.Fatalf("status=%s err=%q; want completed after one fresh sign-in", trace.Status, trace.Error)
	}
	if fake.signIns != 1 || fake.refused != 1 || fake.served != 1 {
		t.Fatalf("signIns=%d refused=%d served=%d; want exactly one retry", fake.signIns, fake.refused, fake.served)
	}
}

func TestAgentRunOnHFModelNeverFallsBackToDeviceToken(t *testing.T) {
	bridge, _, recorder := newAgentOpenWebUIBridge(t, false)
	trace, _ := bridge.runAgentLoop(context.Background(), "hfagent", "hello", "hf.co/o/m:Q4_K_M", "", nil)
	if trace.Status != "failed" {
		t.Fatalf("status=%s; want failed without OpenWebUI credentials", trace.Status)
	}
	if recorder.sawHeader("Bearer " + agentTestDeviceToken) {
		t.Fatal("the Tiiny device token was sent to OpenWebUI after the sign-in failed")
	}
}
