package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const extRouteTestToken = "fake-ext-token-value"

func newExtRouteBridge(t *testing.T) (*Bridge, *fakeExtMCP) {
	t.Helper()
	fake := useFakeExtMCP(t, newFakeExtMCP())
	fake.view = extServerView{Name: "pc", URL: "http://192.168.7.20:8765/mcp", Network: "lan", Enabled: true, TimeoutSec: 30, TokenSet: true, State: "ready"}
	fake.servers = []extServerView{fake.view}
	return newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}), fake
}

func extRoute(bridge *Bridge, method, path, body string) (int, string) {
	rec := authTestRequest(bridge, method, path, body, "admin-token", lanTestRemoteAddr)
	return rec.Code, rec.Body.String()
}

func TestExtMCPRoutesCallTheProvider(t *testing.T) {
	bridge, fake := newExtRouteBridge(t)
	cases := []struct {
		method, path, body string
		wantOp             string
	}{
		{http.MethodPost, "/router/ext-mcp", `{"name":"pc","url":"http://192.168.7.20:8765/mcp","network":"lan","token":"` + extRouteTestToken + `","pin_all":true}`, "upsert:pc"},
		{http.MethodPost, "/router/ext-mcp/pc/refresh", ``, "refresh:pc"},
		{http.MethodPost, "/router/ext-mcp/pc/pin", `{"pins":[{"name":"cmd_git_status","sha256":"` + strings.Repeat("a", 64) + `","no_approval":true}]}`, "pin:pc"},
		{http.MethodDelete, "/router/ext-mcp/pc", ``, "remove:pc"},
	}
	for i, tc := range cases {
		status, body := extRoute(bridge, tc.method, tc.path, tc.body)
		if status != http.StatusOK || strings.Contains(body, extRouteTestToken) {
			t.Fatalf("%s %s = %d %s", tc.method, tc.path, status, body)
		}
		if len(fake.admin) != i+1 || fake.admin[i] != tc.wantOp {
			t.Fatalf("%s %s: provider calls = %v, want %s last", tc.method, tc.path, fake.admin, tc.wantOp)
		}
	}
	if in := fake.upserts[0]; in.Token == nil || *in.Token != extRouteTestToken || !in.PinAll || in.Network != "lan" {
		t.Fatalf("upsert input = %+v", in)
	}
	if pins := fake.pins[0]; len(pins) != 1 || pins[0].Name != "cmd_git_status" || !pins[0].NoApproval {
		t.Fatalf("pins = %+v", pins)
	}
	status, body := extRoute(bridge, http.MethodGet, "/router/ext-mcp", "")
	if status != http.StatusOK || !strings.Contains(body, `"token_set":true`) || !strings.Contains(body, `"servers"`) || strings.Contains(body, extRouteTestToken) {
		t.Fatalf("GET = %d %s", status, body)
	}
}

func TestExtMCPRoutesRefuseBadRequests(t *testing.T) {
	bridge, fake := newExtRouteBridge(t)
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"unknown field", http.MethodPost, "/router/ext-mcp", `{"name":"pc","command":"sh"}`, http.StatusBadRequest, "invalid_json"},
		{"trailing data", http.MethodPost, "/router/ext-mcp", `{"name":"pc"} {}`, http.StatusBadRequest, "invalid_json"},
		{"body over 16 KiB", http.MethodPost, "/router/ext-mcp", `{"name":"` + strings.Repeat("a", 17<<10) + `"}`, http.StatusRequestEntityTooLarge, "request_too_large"},
		{"pin unknown field", http.MethodPost, "/router/ext-mcp/pc/pin", `{"pins":[],"all":true}`, http.StatusBadRequest, "invalid_json"},
		{"bad server name", http.MethodDelete, "/router/ext-mcp/PC_1", ``, http.StatusNotFound, "ext_mcp_not_found"},
		{"unknown sub-route", http.MethodPost, "/router/ext-mcp/pc/run", ``, http.StatusNotFound, "not_found"},
		{"method", http.MethodPut, "/router/ext-mcp", `{}`, http.StatusMethodNotAllowed, "method_not_allowed"},
		{"method on a server", http.MethodGet, "/router/ext-mcp/pc", ``, http.StatusMethodNotAllowed, "method_not_allowed"},
	}
	for _, tc := range cases {
		rec := authTestRequest(bridge, tc.method, tc.path, tc.body, "admin-token", lanTestRemoteAddr)
		if rec.Code != tc.status {
			t.Fatalf("%s: status = %d, want %d: %s", tc.name, rec.Code, tc.status, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), tc.code)
	}
	if len(fake.admin) != 0 {
		t.Fatalf("a refused request reached the provider: %v", fake.admin)
	}
}

func TestExtMCPRoutesMapProviderErrors(t *testing.T) {
	bridge, fake := newExtRouteBridge(t)
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{errExtMCPOff, http.StatusNotFound, "ext_mcp_off"},
		{fmt.Errorf("%w: pc", errExtMCPNotFound), http.StatusNotFound, "ext_mcp_not_found"},
		{fmt.Errorf("%w: url must be a literal LAN IP", errExtMCPInvalid), http.StatusBadRequest, "ext_mcp_invalid"},
		{fmt.Errorf("registry: %w", errAutomationStateTooLarge), http.StatusInsufficientStorage, "ext_mcp_state_too_large"},
		{fmt.Errorf("%w: HTTP 500", errExtMCPUpstream), http.StatusBadGateway, "ext_mcp_upstream"},
		{fmt.Errorf("tools/list: %w", context.DeadlineExceeded), http.StatusGatewayTimeout, "ext_mcp_timeout"},
		{errors.New("something else"), http.StatusInternalServerError, "ext_mcp_error"},
	}
	for _, tc := range cases {
		fake.adminErr = tc.err
		rec := authTestRequest(bridge, http.MethodPost, "/router/ext-mcp/pc/refresh", "", "admin-token", lanTestRemoteAddr)
		if rec.Code != tc.status {
			t.Fatalf("%v: status = %d, want %d: %s", tc.err, rec.Code, tc.status, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), tc.code)
	}
}

// With the feature off the route looks absent, whatever the method.
func TestExtMCPRoutesAnswer404WhenOff(t *testing.T) {
	bridge, fake := newExtRouteBridge(t)
	fake.mode = extMCPOff
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := authTestRequest(bridge, method, "/router/ext-mcp", `{"name":"pc"}`, "admin-token", lanTestRemoteAddr)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s while off = %d %s", method, rec.Code, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), "ext_mcp_off")
	}
	if len(fake.admin) != 0 {
		t.Fatalf("provider called while off: %v", fake.admin)
	}
}

func TestExtMCPRoutesAreAdminOnlyAndAudited(t *testing.T) {
	bridge, fake := newExtRouteBridge(t)
	rec := authTestRequest(bridge, http.MethodGet, "/router/ext-mcp", "", "client-token", lanTestRemoteAddr)
	if rec.Code != http.StatusUnauthorized { // as every admin route (security matrix)
		t.Fatalf("client token = %d %s", rec.Code, rec.Body.String())
	}
	rec = authTestRequest(bridge, http.MethodGet, "/router/ext-mcp", "", "admin-token", "198.51.100.7:40000")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin token from outside the LAN = %d %s", rec.Code, rec.Body.String())
	}
	if len(fake.admin) != 0 {
		t.Fatalf("provider called: %v", fake.admin)
	}
	for _, path := range []string{"/router/ext-mcp", "/router/ext-mcp/pc", "/router/ext-mcp/pc/pin", "/router/ext-mcp/pc/refresh"} {
		if !isAuditedChange(http.MethodPost, path) || !isAuditedChange(http.MethodDelete, path) {
			t.Fatalf("%s is not an audited change", path)
		}
		if isAuditedChange(http.MethodGet, path) {
			t.Fatalf("GET %s is an audited change", path)
		}
	}
}
