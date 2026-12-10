package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMCPSideEffectPermissionsCoverAllTools(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
	})
	ephemeralToken, _, err := issueEphemeralToken("ephemeral-client", time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ephemeralMu.Lock()
		delete(ephemeralTokens, ephemeralToken)
		ephemeralMu.Unlock()
	})

	cases := []struct {
		name string
		args map[string]any
	}{
		{"route_set", map[string]any{"client": "codex", "mode": "invalid"}},
		{"tiiny_model_control", map[string]any{"action": "invalid"}},
		{"tiiny_chat", map[string]any{}},
		{"tiiny_generate_image", map[string]any{}},
		{"tiiny_tts", map[string]any{}},
		{"tiiny_model_test", map[string]any{}},
		{"agent_run", map[string]any{}},
		{"local_agent_task", map[string]any{}},
		{"tiiny_webapp_control", map[string]any{"action": "start"}},
		{"tiiny_hf_pull", map[string]any{}},
		{"tiiny_hf_delete", map[string]any{}},
		{"tiiny_hf_load", map[string]any{}},
		{"tiiny_hf_unload", map[string]any{}},
	}
	seen := make(map[string]bool)
	for _, test := range cases {
		if !mcpToolSideEffect(test.name, test.args) {
			t.Fatalf("%s is missing from side-effect policy", test.name)
		}
		seen[test.name] = true
	}
	for name := range staticMCPSideEffectTools {
		if !seen[name] {
			t.Fatalf("side-effect tool %s has no permission test", name)
		}
	}
	// Every external tool changes something somewhere and needs the admin token;
	// no static tool may take the ext_ namespace.
	if !mcpToolSideEffect("ext_pc__cmd_git_status", nil) || !mcpToolNeedsAdmin("ext_pc__cmd_git_status", nil) {
		t.Fatal("ext_ tools are not side-effecting and admin-only")
	}
	for _, tool := range mcpToolList() {
		if name, _ := tool["name"].(string); isExtMCPToolName(name) {
			t.Fatalf("static MCP tool %s uses the ext_ namespace", name)
		}
	}
	for _, action := range []string{"list", "running"} {
		if mcpToolSideEffect("tiiny_webapp_control", map[string]any{"action": action}) {
			t.Fatalf("read-only webapp action %s requires admin", action)
		}
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			adminResult := callMCPTool(t, bridge, "admin-token", test.name, test.args)
			if strings.Contains(mcpResultText(t, adminResult), "permission_error") {
				t.Fatalf("admin request was denied: %#v", adminResult)
			}

			for credential, token := range map[string]string{
				"client":    "client-token",
				"ephemeral": ephemeralToken,
			} {
				t.Run(credential, func(t *testing.T) {
					result := callMCPTool(t, bridge, token, test.name, test.args)
					text := mcpResultText(t, result)
					if !strings.Contains(text, "permission_error") {
						t.Fatalf("side-effect request was not denied: %#v", result)
					}
				})
			}
		})
	}
}

func callMCPTool(t *testing.T, bridge *Bridge, token, name string, args map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MCP status = %d: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Result
}

func mcpResultText(t *testing.T, result map[string]any) string {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("MCP result content = %#v", result["content"])
	}
	item, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("MCP result item = %#v", content[0])
	}
	text, _ := item["text"].(string)
	return text
}

func TestMCPClientTokenIsLimitedToAllowlistedTools(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
	})
	denied := []struct {
		name string
		args map[string]any
	}{
		{"local_extract", map[string]any{"path": "/proc/self/environ", "json_schema": "{}"}},
		{"local_summarize_file", map[string]any{"path": "/etc/passwd"}},
		{"local_summarize_dir", map[string]any{"path": "/"}},
		{"local_grep_explain", map[string]any{"path": "/", "pattern": "token"}},
		{"local_log_digest", map[string]any{"command_output": "x"}},
		{"local_draft", map[string]any{"spec": "x"}},
		{"local_llm", map[string]any{"prompt": "x"}},
		{"tool_that_does_not_exist", map[string]any{}},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			text := mcpResultText(t, callMCPTool(t, bridge, "client-token", tc.name, tc.args))
			if !strings.Contains(text, "permission_error") {
				t.Fatalf("client token was not denied: %s", text)
			}
		})
	}

	listed := make(map[string]bool)
	for _, tool := range mcpToolList() {
		name, _ := tool["name"].(string)
		listed[name] = true
	}
	for name := range mcpClientAllowedTools {
		if !listed[name] {
			t.Errorf("allowlisted tool %s is not a listed MCP tool", name)
		}
		if mcpToolNeedsAdmin(name, nil) {
			t.Errorf("allowlisted tool %s still needs admin", name)
		}
	}
	text := mcpResultText(t, callMCPTool(t, bridge, "client-token", "tiiny_stats", map[string]any{}))
	if strings.Contains(text, "permission_error") {
		t.Fatalf("read-only tool was denied to a client token: %s", text)
	}
}
