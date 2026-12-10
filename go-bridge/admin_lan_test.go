package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// lanTestRemoteAddr is the peer address of a client on the router's LAN.
const lanTestRemoteAddr = "192.168.1.50:40000"

// lanTestRequest builds a request that arrives from the LAN. Tests that call
// admin routes must use it: httptest.NewRequest alone yields a documentation
// address (192.0.2.1), which the bridge rightly treats as a public client.
func lanTestRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = lanTestRemoteAddr
	return req
}

func TestIsLANOrLoopbackHasNoTestOnlyExceptions(t *testing.T) {
	cases := map[string]bool{
		"":                   false, // unknown peer
		"192.0.2.1:1234":     false, // httptest's default, a public documentation address
		"not-an-address":     false,
		"8.8.8.8:53":         false,
		"[2001:db8::1]:443":  false,
		"127.0.0.1:1":        true,
		"[::1]:1":            true,
		"192.168.1.50:40000": true,
		"10.1.2.3:1":         true,
		"172.16.0.9:1":       true,
		"100.100.1.1:1":      true, // Tailscale / CGNAT
		"[fe80::1]:1":        true,
		"[fd00::1]:1":        true,
		internalRemoteAddr:   true,
		"100.128.0.1:1":      false,
		"172.32.0.1:1":       false,
		"169.254.10.10:80":   true,
	}
	for remote, want := range cases {
		if got := isLANOrLoopback(remote); got != want {
			t.Errorf("isLANOrLoopback(%q) = %v, want %v", remote, got, want)
		}
	}
}

func TestAdminRouteRefusesUnknownAndDocumentationPeers(t *testing.T) {
	bridge, err := newBridge(Config{BridgeToken: "admin-secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("newBridge: %v", err)
	}
	for _, remote := range []string{"", "192.0.2.1:1234"} {
		req := httptest.NewRequest(http.MethodGet, "/router/info", nil)
		req.RemoteAddr = remote
		req.Header.Set("Authorization", "Bearer admin-secret")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "admin_lan_only") {
			t.Errorf("remote %q: got %d %s, want 403 admin_lan_only", remote, rec.Code, rec.Body.String())
		}
	}
	req := lanTestRequest(http.MethodGet, "/router/info", nil)
	req.Header.Set("Authorization", "Bearer admin-secret")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("LAN admin request: got %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// The bridge calls its own admin routes for some features (here: the MCP
// model test tool). Such a request never crosses a socket and must be marked
// as loopback by the caller, not waved through by a placeholder address.
func TestInternalSubRequestsCarryLoopbackPeer(t *testing.T) {
	req := newInternalRequest(http.MethodPost, "/router/modeltest", strings.NewReader("{}"))
	if req.RemoteAddr != internalRemoteAddr || !isLoopbackRemote(req.RemoteAddr) {
		t.Fatalf("internal request peer = %q, want loopback %q", req.RemoteAddr, internalRemoteAddr)
	}
	bridge, err := newBridge(Config{BridgeToken: "admin-secret", OpenAIUpstream: "http://127.0.0.1:1/v1", AnthropicUp: "http://127.0.0.1:1", OllamaUp: "http://127.0.0.1:1", Timeout: time.Second})
	if err != nil {
		t.Fatalf("newBridge: %v", err)
	}
	result := bridge.executeMCPModelTest(context.Background(), map[string]any{"suite": "smoke", "models": []any{"m"}})
	content, _ := result["content"].([]map[string]any)
	if len(content) != 1 {
		t.Fatalf("unexpected tool result: %#v", result)
	}
	text, _ := content[0]["text"].(string)
	if strings.Contains(text, "admin_lan_only") || !strings.Contains(text, `"run_id"`) {
		t.Fatalf("internal admin sub-request did not reach the model test route: %s", text)
	}
}
