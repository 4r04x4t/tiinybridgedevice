package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrepareToolCallingProtocolAddsBoundedInstructions(t *testing.T) {
	req := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "hello"}},
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "search"}},
		},
	}
	if !prepareToolCallingProtocol(req) {
		t.Fatal("tool protocol not applied")
	}
	messages := req["messages"].([]any)
	system := messages[0].(map[string]any)
	if system["role"] != "system" || !strings.Contains(system["content"].(string), "search") {
		t.Fatalf("system instruction = %#v", system)
	}
}

func TestNormalizeToolResponseTextAndAnthropicBlocks(t *testing.T) {
	textRaw := []byte(`{"choices":[{"message":{"content":"{\"tool\":\"search\",\"arguments\":{\"q\":\"tiiny\"}}"}}]}`)
	normalized, changed := normalizeToolResponse(textRaw)
	if !changed || !strings.Contains(string(normalized), `"name":"search"`) {
		t.Fatalf("text normalization = %v %s", changed, normalized)
	}

	anthropicRaw := []byte(`{"choices":[{"message":{"content":[{"type":"text","text":"checking"},{"type":"tool_use","id":"tool_1","name":"search","input":{"q":"tiiny"}}]}}]}`)
	normalized, changed = normalizeToolResponse(anthropicRaw)
	if !changed || !strings.Contains(string(normalized), `"content":"checking"`) || !strings.Contains(string(normalized), `"id":"tool_1"`) {
		t.Fatalf("Anthropic normalization = %v %s", changed, normalized)
	}
}

func TestInvalidToolJSONRetriesOnceAndNormalizes(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		if calls.Load() == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"content": `{"tool":"search","arguments":{oops}`,
				}}},
			})
			return
		}
		messages := request["messages"].([]any)
		if !strings.Contains(messages[len(messages)-1].(map[string]any)["content"].(string), "invalid JSON") {
			t.Errorf("repair hint missing: %#v", messages)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{
				"content": `{"tool":"search","arguments":{"q":"tiiny"}}`,
			}}},
		})
	}))
	defer upstream.Close()
	bridge, err := newBridge(Config{
		OpenAIUpstream: upstream.URL + "/v1",
		AnthropicUp:    upstream.URL,
		OllamaUp:       upstream.URL,
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model":"local",
		"messages":[{"role":"user","content":"search"}],
		"tools":[{"type":"function","function":{"name":"search","parameters":{"type":"object"}}}]
	}`))
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("repair status=%d calls=%d body=%s", rec.Code, calls.Load(), rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tool_calls"`) || !strings.Contains(rec.Body.String(), `"arguments":"{\"q\":\"tiiny\"}"`) {
		t.Fatalf("normalized response = %s", rec.Body.String())
	}
}
