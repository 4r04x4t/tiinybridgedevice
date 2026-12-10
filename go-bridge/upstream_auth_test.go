package main

// Tests for applyUpstreamAuth: which credential, if any, the bridge puts on a
// request to the device. A fake upstream records the credential headers it
// receives on an OpenAI path and on two Anthropic paths.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// authProbe is a fake device that records the credential headers of every
// request and answers with a minimal chat completion.
type authProbe struct {
	mu     sync.Mutex
	seen   []string // "<path> authorization=<value> x-api-key=<value>"
	server *httptest.Server
}

func newAuthProbe(t *testing.T) *authProbe {
	t.Helper()
	probe := &authProbe{}
	probe.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		probe.mu.Lock()
		probe.seen = append(probe.seen, r.URL.Path+" authorization="+r.Header.Get("Authorization")+" x-api-key="+r.Header.Get("x-api-key"))
		probe.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(probe.server.Close)
	return probe
}

func (probe *authProbe) requests() []string {
	probe.mu.Lock()
	defer probe.mu.Unlock()
	return append([]string(nil), probe.seen...)
}

// upstreamAuthPath is one client-facing route and the device path it reaches.
type upstreamAuthPath struct {
	name       string
	clientPath string
	body       string
	devicePath string
}

var upstreamAuthPaths = []upstreamAuthPath{
	{"openai chat", "/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`, "/v1/chat/completions"},
	{"anthropic messages", "/anthropic/v1/messages", `{"model":"test-model","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, "/v1/chat/completions"},
	// A body without "messages" is relayed to the Anthropic upstream as is.
	{"anthropic relay", "/anthropic/v1/messages", `{"model":"test-model"}`, "/v1/messages"},
}

func serveUpstreamAuth(t *testing.T, cfg Config, path upstreamAuthPath, header map[string]string) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	probe := newAuthProbe(t)
	cfg.OpenAIUpstream = probe.server.URL + "/v1"
	cfg.AnthropicUp = probe.server.URL
	bridge := newRouteTestBridge(t, cfg)
	req := httptest.NewRequest(http.MethodPost, path.clientPath, strings.NewReader(path.body))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range header {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec, probe.requests()
}

func assertUpstreamAuth(t *testing.T, cfg Config, path upstreamAuthPath, header map[string]string, wantAuthorization string) {
	t.Helper()
	rec, seen := serveUpstreamAuth(t, cfg, path, header)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	want := []string{path.devicePath + " authorization=" + wantAuthorization + " x-api-key="}
	if len(seen) != 1 || seen[0] != want[0] {
		t.Errorf("device saw %q, want %q", seen, want)
	}
}

// With its own credentials configured, the bridge never passes the caller's
// credential on: that credential authenticates against the bridge.
func TestUpstreamAuthNeverForwardsBridgeCredentials(t *testing.T) {
	callers := []struct {
		name   string
		cfg    Config
		header map[string]string
	}{
		{"admin bearer token", Config{BridgeToken: "admin-token"}, map[string]string{"Authorization": "Bearer admin-token"}},
		{"admin x-api-key", Config{BridgeToken: "admin-token"}, map[string]string{"x-api-key": "admin-token"}},
		{"client bearer token", Config{ClientTokens: "codex=client-token"}, map[string]string{"Authorization": "Bearer client-token"}},
		{"client x-api-key", Config{ClientTokens: "codex=client-token"}, map[string]string{"x-api-key": "client-token"}},
	}
	for _, path := range upstreamAuthPaths {
		for _, caller := range callers {
			t.Run(path.name+"/"+caller.name, func(t *testing.T) {
				assertUpstreamAuth(t, caller.cfg, path, caller.header, "")
			})
		}
	}
}

// In open mode (no bridge credentials at all) a client-supplied key is taken
// to be a device key and passed through.
func TestUpstreamAuthOpenModeForwardsClientKey(t *testing.T) {
	callers := []struct {
		name   string
		header map[string]string
	}{
		{"bearer", map[string]string{"Authorization": "Bearer device-key"}},
		{"x-api-key", map[string]string{"x-api-key": "device-key"}},
	}
	for _, path := range upstreamAuthPaths {
		for _, caller := range callers {
			t.Run(path.name+"/"+caller.name, func(t *testing.T) {
				assertUpstreamAuth(t, Config{}, path, caller.header, "Bearer device-key")
			})
		}
	}
}

// A claude.ai subscription OAuth token is never passed on, in any mode.
func TestUpstreamAuthNeverForwardsSubscriptionOAuthToken(t *testing.T) {
	headers := map[string]map[string]string{
		"bearer":    {"Authorization": "Bearer sk-ant-oat01-forbidden"},
		"x-api-key": {"x-api-key": "sk-ant-oat01-forbidden"},
	}
	for _, path := range upstreamAuthPaths {
		for name, header := range headers {
			t.Run(path.name+"/"+name, func(t *testing.T) {
				rec, seen := serveUpstreamAuth(t, Config{}, path, header)
				for _, request := range seen {
					if strings.Contains(request, "sk-ant-oat") {
						t.Errorf("device saw the OAuth token: %q", request)
					}
				}
				// The Anthropic adapter refuses such a request outright.
				if path.name == "anthropic messages" && (rec.Code != http.StatusForbidden || len(seen) != 0) {
					t.Errorf("status = %d, device requests = %q; want 403 and none", rec.Code, seen)
				}
			})
		}
	}
}

// The device token the bridge holds always wins over anything the caller sent.
func TestUpstreamAuthPrefersDeviceToken(t *testing.T) {
	for _, path := range upstreamAuthPaths {
		t.Run(path.name, func(t *testing.T) {
			assertUpstreamAuth(t, Config{TiinyAPIKey: "test-token"}, path, map[string]string{"x-api-key": "device-key"}, "Bearer test-token")
		})
	}
}

// A kiosk token alone also takes the bridge out of open mode. Kiosk callers
// cannot run inference, so this checks the rule on the function itself.
func TestUpstreamAuthKioskTokenDisablesForwarding(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{KioskToken: "kiosk-token"})
	src := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	src.Header.Set("Authorization", "Bearer some-caller-key")
	dst := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	bridge.applyUpstreamAuth(dst, src)

	if got := dst.Header.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
}
