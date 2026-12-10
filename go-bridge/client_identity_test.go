//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func identityTestRequest(token, clientHeader string) *http.Request {
	req := lanTestRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("User-Agent", "curl/8.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if clientHeader != "" {
		req.Header.Set("X-Tiiny-Client", clientHeader)
	}
	return req
}

func TestClientNameOfAdminAndOpenModeCallers(t *testing.T) {
	secured := Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}
	cases := []struct {
		name   string
		cfg    Config
		token  string
		header string
		want   string
	}{
		{"admin token without a header", secured, "admin-token", "", "admin"},
		{"admin token names itself", secured, "admin-token", "WebUI", "webui"},
		{"client token keeps its own name", secured, "client-token", "", "codex"},
		{"client token cannot pick another name", secured, "client-token", "admin", "codex"},
		{"open mode without a header", Config{}, "", "", "local"},
		{"open mode honours the header", Config{}, "", "cli", "cli"},
		{"open mode ignores a stray token", Config{}, "whatever", "", "local"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newRouteTestBridge(t, tc.cfg)
			if got := bridge.clientTokenName(identityTestRequest(tc.token, tc.header)); got != tc.want {
				t.Fatalf("clientTokenName = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUnnamedCredentialKeepsAnAnonymousName(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", KioskToken: "kiosk-token"})
	for _, token := range []string{"", "wrong-token", "kiosk-token"} {
		// The header must not give an unnamed caller a name of its choice.
		got := bridge.clientTokenName(identityTestRequest(token, "admin"))
		if !strings.HasPrefix(got, "anonymous-") {
			t.Errorf("token %q is named %q, want an anonymous-<hash> name", token, got)
		}
	}
}

func routeListing(t *testing.T, bridge *Bridge, token string) map[string]string {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", token, lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /router/route = %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Routes []ClientRoute `json:"routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	modes := make(map[string]string, len(payload.Routes))
	for _, route := range payload.Routes {
		if _, twice := modes[route.Client]; twice {
			t.Fatalf("client %q is listed twice: %s", route.Client, rec.Body.String())
		}
		modes[route.Client] = route.Mode
	}
	return modes
}

func TestRouteListAlwaysShowsWellKnownClients(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	setTestRouteMode(t, bridge, "cli", routeModeAuto)
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	modes := routeListing(t, bridge, "admin-token")

	want := map[string]string{
		"admin": routeModeLocal, "cli": routeModeAuto, "webui": routeModeLocal,
		"telegram": routeModeLocal, "codex": routeModeCloud,
	}
	for client, mode := range want {
		if modes[client] != mode {
			t.Errorf("route of %q = %q, want %q (all: %v)", client, modes[client], mode, modes)
		}
	}
	if _, listed := modes["local"]; listed {
		t.Errorf("\"local\" is listed although the bridge is not in open mode: %v", modes)
	}
}

func TestRouteListShowsLocalClientInOpenMode(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})

	modes := routeListing(t, bridge, "")

	for _, client := range []string{"admin", "cli", "webui", "telegram", "local"} {
		if modes[client] != routeModeLocal {
			t.Errorf("route of %q = %q, want local (all: %v)", client, modes[client], modes)
		}
	}
}

func TestClaudeRefusalNamesTheClientAndItsRouteUnlocksIt(t *testing.T) {
	fixture := newClaudeRouteFixture(t)
	ask := func() *httptest.ResponseRecorder {
		body := `{"model":"claude-sonnet-4-20250514","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
		return authTestRequest(fixture.bridge, http.MethodPost, "/anthropic/v1/messages", body, "admin-token", lanTestRemoteAddr)
	}

	refused := ask()

	if refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), `client \"admin\" is in local route mode`) {
		t.Fatalf("admin without a client header = %d %s", refused.Code, refused.Body.String())
	}
	records := auditSnapshot()
	if last := records[len(records)-1]; last.Action != "cloud_route" || !strings.Contains(last.Reason, "admin") {
		t.Fatalf("audit record does not name the client: %+v", last)
	}

	post := authTestRequest(fixture.bridge, http.MethodPost, "/router/route", `{"client":"admin","mode":"auto"}`, "admin-token", lanTestRemoteAddr)
	if post.Code != http.StatusOK {
		t.Fatalf("set route = %d %s", post.Code, post.Body.String())
	}
	if allowed := ask(); allowed.Code != http.StatusOK || fixture.cloudHits.Load() != 1 {
		t.Fatalf("after route admin=auto: %d %s (cloud hits %d)", allowed.Code, allowed.Body.String(), fixture.cloudHits.Load())
	}
}

func TestCLISendsItsClientNameOnEveryRequest(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("X-Tiiny-Client")
		mu.Unlock()
		if r.URL.Path == "/router/logs/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: line\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	if _, _, err := newCLIRequestFunc(server.URL, "admin-token")(http.MethodGet, "/router/route", nil); err != nil {
		t.Fatal(err)
	}
	if code := followSSELogs(server.URL+"/router/logs/stream", "admin-token"); code != 0 {
		t.Fatalf("followSSELogs = %d", code)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/router/route", "/router/logs/stream"} {
		if seen[path] != "cli" {
			t.Errorf("%s carried X-Tiiny-Client %q, want \"cli\"", path, seen[path])
		}
	}
}

func TestOpenModeCallerCanLeaveLocalRouteMode(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for header, name := range map[string]string{"": "local", "cli": "cli"} {
		if !bridge.requestWantsLocalEgress(identityTestRequest("", header)) {
			t.Errorf("header %q: a caller without a stored route must start in local mode", header)
		}
		setTestRouteMode(t, bridge, name, routeModeAuto)
		if bridge.requestWantsLocalEgress(identityTestRequest("", header)) {
			t.Errorf("header %q: still pinned to local egress after route %q was set to auto", header, name)
		}
	}
}
