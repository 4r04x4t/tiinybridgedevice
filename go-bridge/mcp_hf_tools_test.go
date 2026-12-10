package main

import (
	"context"
	"strings"
	"testing"
)

func TestMCPHFToolsListedAsAdminSideEffects(t *testing.T) {
	for _, name := range []string{"tiiny_hf_pull", "tiiny_hf_delete"} {
		found := false
		for _, tool := range mcpToolList() {
			if tool["name"] == name {
				found = true
				ann, _ := tool["annotations"].(map[string]any)
				if ann["readOnlyHint"] != false {
					t.Errorf("%s readOnlyHint = %v", name, ann["readOnlyHint"])
				}
			}
		}
		if !found || !mcpToolNeedsAdmin(name, nil) || !mcpAuditedTools[name] {
			t.Errorf("%s: listed=%v admin=%v audited=%v", name, found, mcpToolNeedsAdmin(name, nil), mcpAuditedTools[name])
		}
	}
}

func TestMCPHFToolsForwardToRoutes(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	for _, name := range []string{"tiiny_hf_pull", "tiiny_hf_delete"} {
		res := bridge.executeMCPTool(context.Background(), name, map[string]any{})
		if res["isError"] != true || !strings.Contains(mcpHFToolText(res), "Missing required argument: model") {
			t.Errorf("%s without model: %v", name, res)
		}
		res = bridge.executeMCPTool(context.Background(), name, map[string]any{"model": "hf.co/org/repo:Q4_K_M", "skip_preflight": true})
		if text := mcpHFToolText(res); strings.Contains(text, "Unknown tool") || text == "" {
			t.Errorf("%s did not reach its route: %q", name, text)
		}
	}
}

func mcpHFToolText(result map[string]any) string {
	content, _ := result["content"].([]map[string]any)
	if len(content) == 0 {
		return ""
	}
	text, _ := content[0]["text"].(string)
	return text
}
