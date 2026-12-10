package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// hfToolText joins the text items of an MCP tool result and returns its
// isError flag.
func hfToolText(t *testing.T, result map[string]any) (string, bool) {
	t.Helper()
	isError, _ := result["isError"].(bool)
	items, _ := result["content"].([]any)
	if len(items) == 0 {
		t.Fatalf("MCP result has no content: %#v", result)
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		m, _ := item.(map[string]any)
		text, _ := m["text"].(string)
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n"), isError
}

// callMCPToolStdio calls a tool the way a local --mcp-stdio client does.
func callMCPToolStdio(t *testing.T, bridge *Bridge, name string, args map[string]any) map[string]any {
	t.Helper()
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	out := (&mcpStdioProxy{bridge: bridge}).handleLine(line)
	var response struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(out, &response); err != nil {
		t.Fatalf("stdio reply: %v: %s", err, out)
	}
	return response.Result
}

type mcpCaller func(t *testing.T, bridge *Bridge, name string, args map[string]any) map[string]any

var hfMCPCallers = map[string]mcpCaller{
	"http": func(t *testing.T, bridge *Bridge, name string, args map[string]any) map[string]any {
		return callMCPTool(t, bridge, "", name, args)
	},
	"stdio": callMCPToolStdio,
}

var hfMCPChatTools = map[string]map[string]any{
	"tiiny_chat": {"prompt": "hi", "model": hfTestModel},
	"local_llm":  {"prompt": "hi", "model": hfTestModel},
}

// tiiny_chat and the local_* tools reach an hf.co/ model through OpenWebUI,
// signed with its session, over HTTP /mcp and local --mcp-stdio.
func TestHFMCPChatToolsReachOpenWebUI(t *testing.T) {
	for via, call := range hfMCPCallers {
		for tool, args := range hfMCPChatTools {
			fake := &fakeHFDevice{}
			bridge := newFakeHFBridge(t, fake, "", Config{})
			text, isError := hfToolText(t, call(t, bridge, tool, args))
			if isError || !strings.Contains(text, "HFOK") {
				t.Fatalf("%s %s: isError=%v text=%q", via, tool, isError, text)
			}
			if leak := fake.deviceTokenLeak(); leak != "" {
				t.Fatalf("%s %s: OpenWebUI path %s received the device token", via, tool, leak)
			}
			if got := fake.seen("/v1/chat/completions"); len(got) != 0 {
				t.Fatalf("%s %s: the hf.co/ model was sent to the native runtime", via, tool)
			}
		}
	}
}

// The tool result is an error with the same clear message as the HTTP routes.
func TestHFMCPChatToolErrorsAreClear(t *testing.T) {
	cases := []struct {
		fake  *fakeHFDevice
		words []string
	}{
		{&fakeHFDevice{signInStatus: http.StatusUnauthorized}, []string{"openwebui_auth_failed", "OPENWEBUI_"}},
		{&fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}, []string{"model_not_found", "hf-pull"}},
	}
	for _, tc := range cases {
		for tool, args := range hfMCPChatTools {
			bridge := newFakeHFBridge(t, tc.fake, "", Config{})
			text, isError := hfToolText(t, callMCPTool(t, bridge, "", tool, args))
			if !isError {
				t.Fatalf("%s: not an error: %q", tool, text)
			}
			for _, word := range tc.words {
				if !strings.Contains(text, word) {
					t.Fatalf("%s: %q does not mention %q", tool, text, word)
				}
			}
		}
	}
}
