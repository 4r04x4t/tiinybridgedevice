package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postAgentChat(bridge *Bridge, agent, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	bridge.handleTiinyAgentChat(rec, req, []byte(body), agent)
	return rec
}

func firstRequest(t *testing.T, model *scriptedModel) map[string]any {
	t.Helper()
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.bodies) == 0 {
		t.Fatal("the model was not called")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(model.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestTiinyAgentChatPassesTheConversationThrough(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{}, contentReply("bonjour"))
	bridge.agents.Upsert(AgentDefinition{Name: "helper", SystemPrompt: "You are the helper agent.", Tools: []string{"tiiny_stats"}})
	rec := postAgentChat(bridge, "helper", `{"model":"tiiny-agent:helper","max_tokens":77,"messages":[
		{"role":"system","content":"Answer in French."},
		{"role":"user","content":"first question"},
		{"role":"assistant","content":"first answer"},
		{"role":"user","content":[{"type":"text","text":"second"},{"type":"text","text":"question"}]}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "bonjour") {
		t.Fatalf("chat = %d %s", rec.Code, rec.Body.String())
	}
	request := firstRequest(t, model)
	if got := request["max_tokens"]; got != float64(77) {
		t.Fatalf("max_tokens = %v, want the caller's 77", got)
	}
	messages, _ := request["messages"].([]any)
	var seen []string
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		seen = append(seen, fmt.Sprintf("%v: %v", message["role"], message["content"]))
	}
	transcript := strings.Join(seen, "\n")
	for _, want := range []string{
		"system: You are the helper agent.", "Answer in French.",
		"user: first question", "assistant: first answer", "user: second\nquestion",
	} {
		if !strings.Contains(transcript, want) {
			t.Fatalf("the model did not receive %q:\n%s", want, transcript)
		}
	}
	if strings.Contains(transcript, "Hello") {
		t.Fatalf("array content was replaced by a placeholder:\n%s", transcript)
	}
}

func TestTiinyAgentChatKeepsTheRequestedModel(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{})
	postAgentChat(bridge, "web", `{"model":"my-model","messages":[{"role":"user","content":"hi"}]}`)
	if got := firstRequest(t, model)["model"]; got != "my-model" {
		t.Fatalf("model sent upstream = %v, want the requested my-model", got)
	}
	bridge, model = newScriptedAgentBridge(t, Config{})
	postAgentChat(bridge, "web", `{"model":"tiiny-agent:web","messages":[{"role":"user","content":"hi"}]}`)
	if got := firstRequest(t, model)["model"]; got != "m" {
		t.Fatalf("model sent upstream = %v, want the agent's default", got)
	}
}

func TestTiinyAgentChatBoundsTheHistory(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{})
	var history []map[string]any
	for i := 0; i < 200; i++ {
		history = append(history, map[string]any{"role": "user", "content": fmt.Sprintf("old question %d %s", i, strings.Repeat("x", 2000))})
		history = append(history, map[string]any{"role": "assistant", "content": "old answer"})
	}
	history = append(history, map[string]any{"role": "user", "content": "newest question"})
	body, _ := json.Marshal(map[string]any{"model": "tiiny-agent:web", "messages": history})
	postAgentChat(bridge, "web", string(body))
	messages, _ := firstRequest(t, model)["messages"].([]any)
	if len(messages) > maxAgentHistoryMessages+2 {
		t.Fatalf("the model received %d messages, want at most %d of history", len(messages), maxAgentHistoryMessages)
	}
	raw, _ := json.Marshal(messages)
	if len(raw) > maxAgentHistoryBytes+4096 || !strings.Contains(string(raw), "newest question") {
		t.Fatalf("history sent upstream = %d bytes, cap %d", len(raw), maxAgentHistoryBytes)
	}
}

func TestTiinyAgentChatReportsAFailedRunAsAnError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model crashed", http.StatusInternalServerError)
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", DefaultModel: "m"})
	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"tiiny-agent:web","stream":%v,"messages":[{"role":"user","content":"hi"}]}`, stream)
		rec := postAgentChat(bridge, "web", body)
		var reply struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &reply)
		if rec.Code != http.StatusBadGateway || reply.Error.Code != "agent_run_failed" || !strings.Contains(reply.Error.Message, "HTTP 500") {
			t.Fatalf("stream=%v: a failed run answered %d %s", stream, rec.Code, rec.Body.String())
		}
	}
	rec := postAgentChat(bridge, "web", `{"model":"tiiny-agent:web","messages":[{"role":"assistant","content":"no user turn"}]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_request_error"`) {
		t.Fatalf("a request without a user message answered %d %s", rec.Code, rec.Body.String())
	}
}

func TestTiinyAgentChatReportsTheStepLimitAsIncomplete(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{},
		toolCallReply("tiiny_stats", `{}`), toolCallReply("tiiny_stats", `{}`))
	bridge.agents.Upsert(AgentDefinition{Name: "looper", Tools: []string{"tiiny_stats"}, MaxSteps: 2})
	rec := postAgentChat(bridge, "looper", `{"model":"tiiny-agent:looper","messages":[{"role":"user","content":"loop"}]}`)
	var reply struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	if rec.Code != http.StatusOK || len(reply.Choices) != 1 || reply.Choices[0].FinishReason != "length" {
		t.Fatalf("a run that hit its step limit answered %d %s", rec.Code, rec.Body.String())
	}
	traces := bridge.agents.ListTraces()
	if len(traces) != 1 || traces[0].Status != "incomplete" {
		t.Fatalf("trace status = %+v, want incomplete", traces)
	}
	if _, completed, _, _ := bridge.agents.MetricsSnapshot(); completed != 0 {
		t.Fatalf("a run that hit its step limit was counted as completed")
	}
}
