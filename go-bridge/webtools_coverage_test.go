package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBridgeWebToolValidationAndSSEFormatting(t *testing.T) {
	definitions := bridgeWebToolDefinitions()
	if len(definitions) != 2 {
		t.Fatalf("tool definitions = %d", len(definitions))
	}
	for _, test := range []struct {
		name string
		args string
		want string
	}{
		{"web_search", `{}`, "missing query"},
		{"web_fetch", `{}`, "missing url"},
		{"unknown", `{}`, "Unknown tool"},
		{"web_fetch", `{"url":"http://127.0.0.1/private"}`, "Fetch error"},
	} {
		if got := executeBridgeWebTool(context.Background(), test.name, test.args); !strings.Contains(got, test.want) {
			t.Fatalf("%s result = %q, want %q", test.name, got, test.want)
		}
	}

	valid := httptest.NewRecorder()
	writeChatResponseAsSSE(valid, []byte(`{
		"id":"chat-1",
		"model":"local-model",
		"choices":[{"message":{"content":"hello"}}],
		"usage":{"prompt_tokens":2,"completion_tokens":1}
	}`))
	if got := valid.Header().Get("Content-Type"); !strings.Contains(got, "text/event-stream") {
		t.Fatalf("stream content type = %q", got)
	}
	for _, want := range []string{`"role":"assistant"`, `"content":"hello"`, `"finish_reason":"stop"`, `"usage"`, "[DONE]"} {
		if !strings.Contains(valid.Body.String(), want) {
			t.Fatalf("stream missing %s: %s", want, valid.Body.String())
		}
	}

	invalid := httptest.NewRecorder()
	writeChatResponseAsSSE(invalid, []byte("not-json"))
	if invalid.Code != http.StatusOK || invalid.Body.String() != "not-json" {
		t.Fatalf("invalid stream fallback = %d %q", invalid.Code, invalid.Body.String())
	}
}

func TestHandleChatWithWebToolsPreservesClientRequests(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"proxied"}}]}`))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})

	for _, body := range []string{
		"not-json",
		`{"model":"local","tools":[{"type":"function","function":{"name":"client_tool"}}]}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		rec := httptest.NewRecorder()
		bridge.handleChatWithWebTools(rec, req, time.Now())
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "proxied") {
			t.Fatalf("body %q = %d %s", body, rec.Code, rec.Body.String())
		}
	}
}
