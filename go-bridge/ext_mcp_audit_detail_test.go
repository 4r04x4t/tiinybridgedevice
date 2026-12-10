package main

import (
	"net/http"
	"strings"
	"testing"
)

// An external call record says who called: the request address and the
// client label, also for a refused call.
func TestExtMCPCallAuditNamesTheCaller(t *testing.T) {
	useEmptyAuditTrail(t)
	bridge, _ := newExtRouteBridge(t)
	extMCPCallTool(t, bridge, "client-token", "ext_pc__cmd_git_status", nil)
	extMCPCallTool(t, bridge, "admin-token", "ext_pc__cmd_git_status", nil)
	recs := auditRecordsWith("ext_mcp_call")
	if len(recs) != 2 {
		t.Fatalf("ext_mcp_call records = %+v", recs)
	}
	byResult := map[string]AuditRecord{}
	for _, rec := range recs {
		byResult[rec.Result] = rec
	}
	denied, ok := byResult["denied"], byResult["ok"]
	if denied.IP != "192.168.1.50" || denied.Label != "codex" {
		t.Fatalf("denied record = %+v, want ip 192.168.1.50 and label codex", denied)
	}
	if ok.IP != "192.168.1.50" {
		t.Fatalf("ok record = %+v, want ip 192.168.1.50", ok)
	}
}

// A registry change names the server it changed, and only a valid server
// name; the token and the URL never reach the record.
func TestExtMCPAdminChangeAuditNamesTheServer(t *testing.T) {
	useEmptyAuditTrail(t)
	bridge, _ := newExtRouteBridge(t)
	cases := []struct {
		method, path, body, want string
	}{
		{http.MethodPost, "/router/ext-mcp", `{"name":"pc","url":"http://192.168.7.20:8765/mcp","network":"lan","token":"` + extRouteTestToken + `"}`, "pc"},
		{http.MethodPost, "/router/ext-mcp/pc/refresh", ``, "pc"},
		{http.MethodDelete, "/router/ext-mcp/pc", ``, "pc"},
		{http.MethodPost, "/router/ext-mcp", `{"name":"Bad Name http://x","url":"http://192.168.7.20:8765/mcp","network":"lan"}`, ""},
	}
	for _, tc := range cases {
		useEmptyAuditTrail(t)
		extRoute(bridge, tc.method, tc.path, tc.body)
		recs := auditRecordsWith("admin_change")
		if len(recs) != 1 || recs[0].Reason != tc.want {
			t.Fatalf("%s %s: admin_change = %+v, want reason %q", tc.method, tc.path, recs, tc.want)
		}
		if strings.Contains(recs[0].Reason, extRouteTestToken) || strings.Contains(recs[0].Reason, "192.168.7.20") {
			t.Fatalf("reason leaks the token or URL: %q", recs[0].Reason)
		}
	}
}
