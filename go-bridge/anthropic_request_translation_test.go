package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func anthropicTestBlocks(t *testing.T, raw string) []any {
	t.Helper()
	var blocks []any
	if err := json.Unmarshal([]byte(raw), &blocks); err != nil {
		t.Fatal(err)
	}
	return blocks
}

func messageRoles(messages []map[string]any) string {
	roles := make([]string, 0, len(messages))
	for _, message := range messages {
		role, _ := message["role"].(string)
		roles = append(roles, role)
	}
	return strings.Join(roles, ",")
}

// Strict chat templates require every tool result to follow the assistant
// turn that asked for it, before any new user text.
func TestAnthropicUserTurnEmitsToolResultsBeforeText(t *testing.T) {
	blocks := anthropicTestBlocks(t, `[
		{"type":"tool_result","tool_use_id":"toolu_1","content":"first result"},
		{"type":"text","text":"now summarise"},
		{"type":"tool_result","tool_use_id":"toolu_2","content":[{"type":"text","text":"second result"}]}
	]`)
	messages := convertAnthropicBlocks("user", blocks)
	if got := messageRoles(messages); got != "tool,tool,user" {
		t.Fatalf("roles = %s, want tool,tool,user", got)
	}
	if messages[0]["tool_call_id"] != "toolu_1" || messages[1]["content"] != "second result" || messages[2]["content"] != "now summarise" {
		t.Fatalf("messages = %#v", messages)
	}
}

func TestAnthropicToolResultImageBecomesPlaceholder(t *testing.T) {
	const imageData = "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo="
	cases := map[string]string{
		"image only":     `[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + imageData + `"}}]}]`,
		"text and image": `[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"screenshot taken"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + imageData + `"}}]}]`,
	}
	for name, raw := range cases {
		messages := convertAnthropicBlocks("user", anthropicTestBlocks(t, raw))
		if len(messages) != 1 || messages[0]["role"] != "tool" {
			t.Fatalf("%s: messages = %#v", name, messages)
		}
		content, _ := messages[0]["content"].(string)
		if strings.Contains(content, imageData) || strings.Contains(content, `"source"`) {
			t.Errorf("%s: base64 image data leaked into the tool message: %q", name, content)
		}
		if !strings.Contains(content, "image/png") || !strings.Contains(content, "omitted") {
			t.Errorf("%s: tool message %q does not mention the omitted image", name, content)
		}
	}
	both := convertAnthropicBlocks("user", anthropicTestBlocks(t, cases["text and image"]))
	if content, _ := both[0]["content"].(string); !strings.HasPrefix(content, "screenshot taken") {
		t.Fatalf("text part lost: %q", content)
	}
}

func compactionTestMessage(role, content string) map[string]any {
	return map[string]any{"role": role, "content": content}
}

func firstNonSystemRole(t *testing.T, oai map[string]any) string {
	t.Helper()
	messages, _ := oai["messages"].([]map[string]any)
	for _, message := range messages {
		if message["role"] != "system" {
			role, _ := message["role"].(string)
			return role
		}
	}
	t.Fatalf("no conversation left: %#v", messages)
	return ""
}

func TestAnthropicCompactionKeepsToolResultsWithTheirCall(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{MaxContextChars: 2000})
	call := compactionTestMessage("assistant", "")
	call["tool_calls"] = []map[string]any{{"id": "toolu_1", "type": "function"}}
	oai := map[string]any{"messages": []map[string]any{
		compactionTestMessage("system", "be brief"),
		compactionTestMessage("user", strings.Repeat("old question ", 200)),
		call,
		compactionTestMessage("tool", "result one"),
		compactionTestMessage("tool", "result two"),
		compactionTestMessage("tool", "result three"),
		compactionTestMessage("user", "what did the tools say?"),
	}}
	if _, err := bridge.applyAnthropicContextGuard(oai); err != nil {
		t.Fatal(err)
	}
	messages := oai["messages"].([]map[string]any)
	if got := messageRoles(messages); got != "system,assistant,tool,tool,tool,user" {
		t.Fatalf("compacted roles = %s, want the tool results kept behind their assistant call", got)
	}
}

func TestAnthropicCompactionDropsOrphanToolResultsWhenTheCallDoesNotFit(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{MaxContextChars: 2000})
	call := compactionTestMessage("assistant", strings.Repeat("long reasoning ", 400))
	call["tool_calls"] = []map[string]any{{"id": "toolu_1", "type": "function"}}
	oai := map[string]any{"messages": []map[string]any{
		compactionTestMessage("system", "be brief"),
		compactionTestMessage("user", "start"),
		call,
		compactionTestMessage("tool", "result one"),
		compactionTestMessage("user", "thanks"),
		compactionTestMessage("assistant", "you are welcome"),
		compactionTestMessage("user", "one more thing"),
	}}
	if _, err := bridge.applyAnthropicContextGuard(oai); err != nil {
		t.Fatal(err)
	}
	if role := firstNonSystemRole(t, oai); role == "tool" {
		t.Fatalf("compacted conversation starts with an orphan tool message: %s", messageRoles(oai["messages"].([]map[string]any)))
	}
	if got := messageRoles(oai["messages"].([]map[string]any)); got != "system,user,assistant,user" {
		t.Fatalf("compacted roles = %s", got)
	}
}
