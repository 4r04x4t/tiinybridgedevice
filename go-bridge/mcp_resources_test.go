package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const rpcInvalidParamsCode = -32602

func newMCPResourceBridge(t *testing.T) *Bridge {
	t.Helper()
	return newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
}

// putAgentUnsaved adds a definition to this bridge only: Upsert would also
// write an oversized test agent to the agents file that the tests share.
func putAgentUnsaved(bridge *Bridge, def AgentDefinition) {
	bridge.agents.mu.Lock()
	defer bridge.agents.mu.Unlock()
	bridge.agents.defs[def.Name] = def
}

// mcpCall sends one JSON-RPC request with the given token and decodes the reply.
func mcpCall(t *testing.T, bridge *Bridge, token, method string, params map[string]any) rpcReply {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	rec := authTestRequest(bridge, http.MethodPost, "/mcp", string(body), token, "192.168.1.74:40000")
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = HTTP %d %s", method, rec.Code, rec.Body.String())
	}
	return decodeRPCReply(t, rec.Body.Bytes())
}

func TestEveryListedMCPResourceCanBeRead(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	var list struct {
		Resources []struct {
			URI  string `json:"uri"`
			Name string `json:"name"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(mcpCall(t, bridge, "admin-token", "resources/list", nil).Result, &list); err != nil || len(list.Resources) == 0 {
		t.Fatalf("resources/list: %v %+v", err, list)
	}
	for _, resource := range list.Resources {
		reply := mcpCall(t, bridge, "admin-token", "resources/read", map[string]any{"uri": resource.URI})
		if reply.Error != nil {
			t.Fatalf("resources/read %s: %+v", resource.URI, reply.Error)
		}
		var read struct {
			Contents []struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(reply.Result, &read); err != nil || len(read.Contents) != 1 {
			t.Fatalf("resources/read %s result: %s", resource.URI, reply.Result)
		}
		content := read.Contents[0]
		var def AgentDefinition
		if content.URI != resource.URI || content.MimeType != "application/json" ||
			json.Unmarshal([]byte(content.Text), &def) != nil || def.Name != resource.Name {
			t.Fatalf("resources/read %s returned %+v", resource.URI, content)
		}
	}
}

func TestEveryListedMCPPromptCanBeFetched(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	var list struct {
		Prompts []struct {
			Name      string `json:"name"`
			Arguments []struct {
				Name     string `json:"name"`
				Required bool   `json:"required"`
			} `json:"arguments"`
		} `json:"prompts"`
	}
	if err := json.Unmarshal(mcpCall(t, bridge, "admin-token", "prompts/list", nil).Result, &list); err != nil || len(list.Prompts) == 0 {
		t.Fatalf("prompts/list: %v %+v", err, list)
	}
	for _, prompt := range list.Prompts {
		if len(prompt.Arguments) != 1 || prompt.Arguments[0].Name != "task" || !prompt.Arguments[0].Required {
			t.Fatalf("prompt %s does not declare its task argument: %+v", prompt.Name, prompt.Arguments)
		}
		reply := mcpCall(t, bridge, "admin-token", "prompts/get", map[string]any{"name": prompt.Name, "arguments": map[string]any{"task": "check the device"}})
		if reply.Error != nil {
			t.Fatalf("prompts/get %s: %+v", prompt.Name, reply.Error)
		}
		var got struct {
			Messages []struct {
				Role    string `json:"role"`
				Content struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(reply.Result, &got); err != nil || len(got.Messages) != 1 {
			t.Fatalf("prompts/get %s result: %s", prompt.Name, reply.Result)
		}
		message, agent := got.Messages[0], strings.TrimPrefix(prompt.Name, "agent_")
		if message.Role != "user" || message.Content.Type != "text" ||
			!strings.Contains(message.Content.Text, fmt.Sprintf("%q", agent)) || !strings.Contains(message.Content.Text, "check the device") {
			t.Fatalf("prompts/get %s message = %+v", prompt.Name, message)
		}
	}
}

func TestMCPReadAndGetRejectUnknownNames(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	cases := []struct {
		method string
		params map[string]any
	}{
		{"resources/read", map[string]any{"uri": "agent://no-such-agent"}},
		{"resources/read", map[string]any{"uri": "file:///etc/passwd"}},
		{"resources/read", map[string]any{"uri": "agent://WEB"}},
		{"resources/read", map[string]any{}},
		{"resources/read", nil},
		{"prompts/get", map[string]any{"name": "agent_no-such-agent", "arguments": map[string]any{"task": "x"}}},
		{"prompts/get", map[string]any{"name": "web", "arguments": map[string]any{"task": "x"}}},
		{"prompts/get", map[string]any{"name": "agent_web"}},
		{"prompts/get", map[string]any{"name": "agent_web", "arguments": map[string]any{"task": strings.Repeat("t", maxAgentTaskRecordBytes+1)}}},
		{"prompts/get", nil},
	}
	for _, tc := range cases {
		reply := mcpCall(t, bridge, "admin-token", tc.method, tc.params)
		if reply.Error == nil || reply.Error.Code != rpcInvalidParamsCode {
			t.Fatalf("%s %v = error %+v result %s, want invalid params", tc.method, tc.params, reply.Error, reply.Result)
		}
		if len(reply.Error.Message) > 512 {
			t.Fatalf("%s error message is %d bytes long", tc.method, len(reply.Error.Message))
		}
	}
}

func TestMCPReadAndGetNeedTheAdminTokenLikeAgentRun(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	for _, method := range []string{"resources/list", "prompts/list"} {
		if reply := mcpCall(t, bridge, "client-token", method, nil); reply.Error != nil {
			t.Fatalf("a client token can no longer call %s: %+v", method, reply.Error)
		}
	}
	calls := map[string]map[string]any{
		"resources/read": {"uri": "agent://web"},
		"prompts/get":    {"name": "agent_web", "arguments": map[string]any{"task": "x"}},
	}
	for method, params := range calls {
		reply := mcpCall(t, bridge, "client-token", method, params)
		if reply.Error == nil || !strings.Contains(reply.Error.Message, "permission_error") || len(reply.Result) != 0 {
			t.Fatalf("a client token used %s: error %+v result %s", method, reply.Error, reply.Result)
		}
	}
}

func TestMCPResourceOutputIsBounded(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	many := make([]string, 0, 5000)
	for i := 0; i < 5000; i++ {
		many = append(many, fmt.Sprintf("tool_%d_%s", i, strings.Repeat("x", 200)))
	}
	putAgentUnsaved(bridge, AgentDefinition{Name: "huge", Description: strings.Repeat("d", 300000),
		SystemPrompt: strings.Repeat("s", 900000), Tools: many, HTTPHosts: many, Approvals: many, Triggers: many})
	for method, params := range map[string]map[string]any{
		"resources/read": {"uri": "agent://huge"},
		"prompts/get":    {"name": "agent_huge", "arguments": map[string]any{"task": "x"}},
	} {
		reply := mcpCall(t, bridge, "admin-token", method, params)
		if reply.Error != nil || len(reply.Result) == 0 || len(reply.Result) > 96*1024 {
			t.Fatalf("%s of a huge agent: error %+v, %d bytes", method, reply.Error, len(reply.Result))
		}
	}
	reply := mcpCall(t, bridge, "admin-token", "resources/read", map[string]any{"uri": "agent://huge"})
	if !strings.Contains(string(reply.Result), "truncated") {
		t.Fatal("the cut system prompt is not marked as truncated")
	}
}

func TestLocalStdioMCPCanReadResourcesAndPrompts(t *testing.T) {
	proxy := &mcpStdioProxy{bridge: newMCPResourceBridge(t)}
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"agent://web"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"agent_web","arguments":{"task":"x"}}}`,
	} {
		reply := decodeRPCReply(t, proxy.handleLine([]byte(line)))
		if reply.Error != nil || len(reply.Result) == 0 {
			t.Fatalf("local stdio %s: %+v", line, reply.Error)
		}
	}
}

func TestMCPListDescriptionsAreBounded(t *testing.T) {
	bridge := newMCPResourceBridge(t)
	putAgentUnsaved(bridge, AgentDefinition{Name: "wordy", Description: strings.Repeat("d", 300000)})
	for _, method := range []string{"resources/list", "prompts/list"} {
		reply := mcpCall(t, bridge, "admin-token", method, nil)
		if reply.Error != nil || len(reply.Result) > 64*1024 {
			t.Fatalf("%s with a 300 kB description: error %+v, %d bytes", method, reply.Error, len(reply.Result))
		}
	}
}
