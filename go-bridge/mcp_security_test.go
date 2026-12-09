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
