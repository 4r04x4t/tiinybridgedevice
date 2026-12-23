package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// tiiny_chat asks an hf.co/ model for a stream and assembles it, so a slow
// generation never waits on response headers for the whole answer.
func TestHFMCPChatStreamsFromOpenWebUI(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_chat", map[string]any{"prompt": "hi", "model": hfTestModel}))
	if isError || text != "HFOK" {
		t.Fatalf("isError=%v text=%q", isError, text)
	}
	sent := fake.seen("/ollama/v1/chat/completions")
	if len(sent) != 1 || !strings.Contains(sent[0].body, `"stream":true`) {
		t.Fatalf("upstream request was not streamed: %+v", sent)
	}
}

// A model that does not start answering within --hf-timeout gives the
// clear model_loading_timeout text in the tool result.
func TestHFMCPChatTimeoutIsClear(t *testing.T) {
	cfg := Config{Timeout: 100 * time.Millisecond, HFTimeout: 300 * time.Millisecond}
	bridge := newSlowHFBridge(t, &fakeHFDevice{}, 3*time.Second, cfg)
	text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_chat", map[string]any{"prompt": "hi", "model": hfTestModel}))
	if !isError || !strings.Contains(text, "model_loading_timeout") || !strings.Contains(text, "tiiny_hf_load") {
		t.Fatalf("isError=%v text=%q", isError, text)
	}
}

// assembleChatStream joins the deltas and keeps the usage.
func TestAssembleChatStream(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"b\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\ndata: [DONE]\n\n"
	raw, err := assembleChatStream(strings.NewReader(stream), "m", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := extractChatContent(raw); got != "ab" || !strings.Contains(string(raw), `"total_tokens":5`) {
		t.Fatalf("assembled %s", raw)
	}
}

// newHFChatStreamBridge builds a bridge whose hf.co/ chats answer with the SSE
// text stream, over a connection that ends properly.
func newHFChatStreamBridge(t *testing.T, stream string) *Bridge {
	t.Helper()
	fake := &fakeHFDevice{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ollama/v1/chat/completions" {
			fake.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(stream))
	}))
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	resetModelsCache(t)
	bridge := newRouteTestBridge(t, Config{DeviceIP: base.Host, OllamaPort: base.Port(),
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret})
	bridge.auth.Set(testDeviceToken)
	return bridge
}

const (
	hfPartialChatChunk = `data: {"choices":[{"index":0,"delta":{"content":"The backup is safe to delete"}}]}` + "\n\n"
	hfChatErrorChunk   = `data: {"error":{"message":"llama runner process has terminated","type":"api_error"}}` + "\n\n"
)

// A stream that reports an error or stops half way is a failed reply, as on
// /v1/responses and /anthropic, not a short answer.
func TestHFMCPChatReportsAFailedStream(t *testing.T) {
	cases := map[string]struct{ stream, want string }{
		"error chunk": {hfPartialChatChunk + hfChatErrorChunk, "llama runner process has terminated"},
		"error only":  {hfChatErrorChunk + "data: [DONE]\n\n", "llama runner process has terminated"},
		"cut off":     {hfPartialChatChunk, "ended before the reply was complete"},
		"empty":       {"", "ended before the reply was complete"},
	}
	for name, tc := range cases {
		for tool, args := range hfMCPChatTools {
			t.Run(name+"/"+tool, func(t *testing.T) {
				bridge := newHFChatStreamBridge(t, tc.stream)
				text, isError := hfToolText(t, callMCPTool(t, bridge, "", tool, args))
				if !isError || !strings.Contains(text, tc.want) {
					t.Fatalf("isError=%v text=%q, want an error with %q", isError, text, tc.want)
				}
			})
		}
	}
}

// Either end mark completes a reply: some backends leave out one of them.
func TestHFMCPChatAcceptsEitherEndOfAStream(t *testing.T) {
	cases := map[string]string{
		"finish_reason only": hfPartialChatChunk + `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		"DONE only":          hfPartialChatChunk + "data: [DONE]\n\n",
	}
	for name, stream := range cases {
		t.Run(name, func(t *testing.T) {
			bridge := newHFChatStreamBridge(t, stream)
			text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_chat", map[string]any{"prompt": "hi", "model": hfTestModel}))
			if isError || text != "The backup is safe to delete" {
				t.Fatalf("isError=%v text=%q", isError, text)
			}
		})
	}
}
