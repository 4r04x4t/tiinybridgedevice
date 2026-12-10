package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestMCPAndAgentRunsAgreeOnWhoIsAdmin(t *testing.T) {
	cases := []struct {
		name  string
		cfg   Config
		token string
		admin bool
	}{
		{"open mode", Config{}, "", true},
		{"admin token", Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}, "admin-token", true},
		{"client token", Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}, "client-token", false},
		{"client token, no admin token configured", Config{ClientTokens: "codex=client-token"}, "client-token", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newRouteTestBridge(t, tc.cfg)

			req := lanTestRequest(http.MethodPost, "/a2a/tasks", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			bridge.markAgentPrivilege(req)
			if got := agentPrivilegeFrom(req.Context()).admin; got != tc.admin {
				t.Errorf("agent run admin = %v, want %v", got, tc.admin)
			}

			// An unknown tool needs the admin token; with it the call gets as far as the dispatcher.
			result := callMCPTool(t, bridge, tc.token, "no_such_admin_tool", map[string]any{})
			denied := strings.Contains(mcpResultText(t, result), "permission_error")
			if denied == tc.admin {
				t.Errorf("MCP admin-only tool denied = %v, want %v (%v)", denied, !tc.admin, result)
			}
		})
	}
}
