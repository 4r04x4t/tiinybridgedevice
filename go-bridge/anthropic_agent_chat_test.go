package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postAnthropicAgentChat(bridge *Bridge, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:40000"
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

func TestAnthropicAgentChatPassesTheConversationThrough(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{}, contentReply("bonjour"))
	bridge.agents.Upsert(AgentDefinition{Name: "helper", SystemPrompt: "You are the helper agent.", Tools: []string{"tiiny_stats"}})

	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:helper","max_tokens":77,"messages":[
		{"role":"user","content":"first question"},
		{"role":"assistant","content":"first answer"},
		{"role":"user","content":[{"type":"text","text":"second question"}]}]}`)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "bonjour") || !strings.Contains(rec.Body.String(), `"stop_reason":"end_turn"`) {
		t.Fatalf("anthropic agent chat = %d %s", rec.Code, rec.Body.String())
	}
	messages, _ := firstRequest(t, model)["messages"].([]any)
	var transcript strings.Builder
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		content, _ := message["content"].(string)
		transcript.WriteString(content + "\n")
	}
	for _, want := range []string{"first question", "first answer", "second question"} {
		if !strings.Contains(transcript.String(), want) {
			t.Fatalf("the model did not receive %q:\n%s", want, transcript.String())
		}
	}
}

func TestAnthropicAgentChatReportsAFailedRun(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"model crashed"}`))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", DefaultModel: "m"})
	if bridge.agents == nil {
		bridge.agents = newAgentStore()
	}
	bridge.agents.Upsert(AgentDefinition{Name: "helper", Model: "m", Tools: []string{"tiiny_stats"}})

	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:helper","messages":[{"role":"user","content":"hi"}]}`)

	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"type":"error"`) {
		t.Fatalf("failed agent run = %d %s, want a 502 in the Anthropic error shape", rec.Code, rec.Body.String())
	}
}
