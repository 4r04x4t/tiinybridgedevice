package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func anthropicEventNames(events []anthropicTestEvent) string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.Name)
	}
	return strings.Join(names, " ")
}

// Claude Code and the stream helper of the Anthropic SDK send "stream": true.
// They read events, so one JSON body leaves them with an empty reply.
func TestAnthropicAgentChatStreamsAnthropicEvents(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{}, toolCallReply("tiiny_stats", `{}`), contentReply("bonjour"))
	bridge.agents.Upsert(AgentDefinition{Name: "helper", Egress: "local", Tools: []string{"tiiny_stats", "web_search"}})

	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:helper","max_tokens":77,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("a streaming request got %d %q: %s", rec.Code, got, rec.Body.String())
	}
	events := parseAnthropicEvents(t, rec.Body.String())
	// One ping starts the stream and one follows each step of the run: they
	// keep the connection alive while the agent works.
	const want = "message_start ping ping ping content_block_start content_block_delta content_block_stop message_delta message_stop"
	if got := anthropicEventNames(events); got != want {
		t.Fatalf("events = %s\nwant     %s", got, want)
	}
	if delta, _ := eventsNamed(events, "content_block_delta")[0].Data["delta"].(map[string]any); delta["text"] != "bonjour" {
		t.Errorf("text delta = %v, want the agent's answer", delta)
	}
	end := eventsNamed(events, "message_delta")[0].Data
	if delta, _ := end["delta"].(map[string]any); delta["stop_reason"] != "end_turn" {
		t.Errorf("message_delta = %v, want stop_reason end_turn", end)
	}
	if end["tools_unavailable"] == nil {
		t.Errorf("message_delta does not name the blocked web_search tool: %v", end)
	}
}

func TestAnthropicAgentChatStreamThatHitsTheStepLimitStopsWithMaxTokens(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{}, toolCallReply("tiiny_stats", `{}`))
	bridge.agents.Upsert(AgentDefinition{Name: "helper", Tools: []string{"tiiny_stats"}, MaxSteps: 1})

	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:helper","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	ends := eventsNamed(parseAnthropicEvents(t, rec.Body.String()), "message_delta")
	if len(ends) != 1 {
		t.Fatalf("a run cut at its step limit = %d %s", rec.Code, rec.Body.String())
	}
	if delta, _ := ends[0].Data["delta"].(map[string]any); delta["stop_reason"] != "max_tokens" {
		t.Fatalf("message_delta = %v, want stop_reason max_tokens", ends[0].Data)
	}
}

// A run that fails before its first step keeps its HTTP error; one that fails
// later ends with an error event and no message_stop, so that a client cannot
// take it for a finished reply.
func TestAnthropicAgentChatStreamReportsAFailedRun(t *testing.T) {
	const body = `{"model":"tiiny-agent:helper","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	failingAfter := func(t *testing.T, replies ...string) *httptest.ResponseRecorder {
		model := &scriptedModel{replies: replies}
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if int(calls.Add(1)) > len(replies) {
				http.Error(w, `{"error":"model crashed"}`, http.StatusInternalServerError)
				return
			}
			model.ServeHTTP(w, r)
		}))
		t.Cleanup(upstream.Close)
		bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", DefaultModel: "m"})
		bridge.agents.Upsert(AgentDefinition{Name: "helper", Egress: "local", Tools: []string{"tiiny_stats", "web_search"}})
		return postAnthropicAgentChat(bridge, body)
	}

	t.Run("before the first step", func(t *testing.T) {
		rec := failingAfter(t)
		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"type":"error"`) {
			t.Fatalf("failed run = %d %s, want a 502 in the Anthropic error shape", rec.Code, rec.Body.String())
		}
	})
	t.Run("after a tool call", func(t *testing.T) {
		rec := failingAfter(t, toolCallReply("tiiny_stats", `{}`))
		events := parseAnthropicEvents(t, rec.Body.String())
		if got := anthropicEventNames(events); got != "message_start ping ping error" {
			t.Fatalf("events = %s: %s", got, rec.Body.String())
		}
	})
}

// Claude Code sends its system prompt as text blocks, and may attach files as
// documents. An agent must get both, as a plain local model does.
func TestAnthropicAgentChatPassesSystemBlocksAndDocuments(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{}, contentReply("bonjour"))
	bridge.agents.Upsert(AgentDefinition{Name: "helper", Tools: []string{"tiiny_stats"}})

	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:helper","max_tokens":77,
		"system":[{"type":"text","text":"Always answer in French."},{"type":"text","text":"Be brief."}],
		"messages":[{"role":"user","content":[
			{"type":"document","source":{"type":"text","media_type":"text/plain","data":"The code word is plum."}},
			{"type":"text","text":"What is the code word?"}]}]}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("agent chat = %d %s", rec.Code, rec.Body.String())
	}
	request := firstRequest(t, model)
	sent, _ := json.Marshal(request["messages"])
	for _, want := range []string{"Always answer in French.", "Be brief.", "The code word is plum.", "What is the code word?"} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("the model did not receive %q: %s", want, sent)
		}
	}
	if request["max_tokens"] != float64(77) {
		t.Errorf("max_tokens = %v, want 77", request["max_tokens"])
	}
}
