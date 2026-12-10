package main

import (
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
