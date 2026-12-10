package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const toolTestRequest = `{
	"model":"local",
	"messages":[{"role":"user","content":"search"}],
	"tools":[{"type":"function","function":{"name":"search","parameters":{"type":"object"}}}]
}`

const plainTestRequest = `{"model":"local","messages":[{"role":"user","content":"search"}]}`

func chatReplyWithContent(content string) []byte {
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop",
		"message":       map[string]any{"role": "assistant", "content": content},
	}}})
	return raw
}

// toolReplyUpstream answers the first call with first and every later call
// with later(w); it counts the calls.
func toolReplyUpstream(calls *atomic.Int32, first string, later func(http.ResponseWriter)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 && later != nil {
			later(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(chatReplyWithContent(first))
	}))
}

func serveChat(t *testing.T, upstreamURL, body string) *httptest.ResponseRecorder {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstreamURL + "/v1"})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	return rec
}

func firstChoice(t *testing.T, rec *httptest.ResponseRecorder) (finish string, message map[string]any) {
	t.Helper()
	var payload struct {
		Choices []struct {
			FinishReason string         `json:"finish_reason"`
			Message      map[string]any `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Choices) == 0 {
		t.Fatalf("reply %d %s (err %v)", rec.Code, rec.Body.String(), err)
	}
	return payload.Choices[0].FinishReason, payload.Choices[0].Message
}

// Text that merely starts with a bracket is an answer, not a broken tool
// call: it must not cost a second inference or be replaced.
func TestBracketTextIsNotRepairedAsToolCall(t *testing.T) {
	answers := []string{
		`["alpha","beta"]`,
		`[1] The first source says so.`,
		`{x | x > 0} is the set of positive numbers.`,
		`{"city": "Paris", "country": "France"} is the record, as requested`,
	}
	for _, answer := range answers {
		var calls atomic.Int32
		upstream := toolReplyUpstream(&calls, answer, nil)
		rec := serveChat(t, upstream.URL, toolTestRequest)
		upstream.Close()
		_, message := firstChoice(t, rec)
		if calls.Load() != 1 || message["content"] != answer || message["tool_calls"] != nil {
			t.Errorf("answer %q: upstream calls=%d reply=%s", answer, calls.Load(), rec.Body.String())
		}
	}
}

func TestFailedToolRepairKeepsTheOriginalReply(t *testing.T) {
	const broken = `{"tool":"search","arguments":{oops}`
	failures := map[string]func(http.ResponseWriter){
		"error status": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`upstream exploded`))
		},
		"dropped connection": func(w http.ResponseWriter) {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		},
	}
	for name, failure := range failures {
		var calls atomic.Int32
		upstream := toolReplyUpstream(&calls, broken, failure)
		rec := serveChat(t, upstream.URL, toolTestRequest)
		upstream.Close()
		if rec.Code != http.StatusOK || calls.Load() != 2 {
			t.Errorf("%s: status=%d calls=%d body=%s, want the original 200", name, rec.Code, calls.Load(), rec.Body.String())
			continue
		}
		if _, message := firstChoice(t, rec); message["content"] != broken {
			t.Errorf("%s: content = %v, want the original reply", name, message["content"])
		}
	}
}

func TestToolNormalizationOnlyForToolRequests(t *testing.T) {
	const jsonAnswer = `{"name":"search","arguments":{"q":"tiiny"}}`
	var calls atomic.Int32
	upstream := toolReplyUpstream(&calls, jsonAnswer, nil)
	defer upstream.Close()

	finish, message := firstChoice(t, serveChat(t, upstream.URL, plainTestRequest))
	if message["content"] != jsonAnswer || message["tool_calls"] != nil || finish != "stop" {
		t.Fatalf("a request without tools got its JSON answer rewritten: finish=%q message=%v", finish, message)
	}

	finish, message = firstChoice(t, serveChat(t, upstream.URL, toolTestRequest))
	if calls, _ := message["tool_calls"].([]any); len(calls) != 1 || finish != "tool_calls" {
		t.Fatalf("tool request: finish_reason=%q message=%v, want one tool call and finish_reason tool_calls", finish, message)
	}
}

func TestToolInstructionSkipsBodiesWithoutMessages(t *testing.T) {
	request := map[string]any{
		"input": "look this up",
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "search"}}},
	}
	if prepareToolCallingProtocol(request) {
		t.Fatal("instruction reported as injected into a body without messages")
	}
	if _, added := request["messages"]; added {
		t.Fatalf("a messages array was added: %#v", request)
	}
}

// The tool instruction is part of the prompt, so the context guardrail has
// to see it: what reaches the upstream must still fit the limit.
func TestToolInstructionIsCountedByContextGuardrail(t *testing.T) {
	const limit = 900
	seen := make(chan []any, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		messages, _ := body["messages"].([]any)
		seen <- messages
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(chatReplyWithContent("done"))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", MaxContextChars: limit})
	messages := make([]any, 0, 8)
	for index := 0; index < 8; index++ {
		messages = append(messages, map[string]any{"role": "user", "content": strings.Repeat("word ", 30)})
	}
	body, _ := json.Marshal(map[string]any{
		"model": "local", "messages": messages,
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "search"}}},
	})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))

	sent := <-seen
	first, _ := sent[0].(map[string]any)
	if text, _ := first["content"].(string); first["role"] != "system" || !strings.Contains(text, "search") {
		t.Fatalf("tool instruction missing from the upstream prompt: %#v", first)
	}
	if size := estimateMessagesChars(sent); size > limit {
		t.Fatalf("upstream prompt is %d chars with %d messages, over the %d limit", size, len(sent), limit)
	}
}
