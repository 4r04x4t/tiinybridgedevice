package main

import (
	"net/http"
	"testing"
)

// hfAnthropicToolsBody is a Claude Code style request: it always sends tools.
func hfAnthropicToolsBody(stream bool) string {
	return `{"model":"` + hfTestModel + `","max_tokens":32,"stream":` + map[bool]string{true: "true", false: "false"}[stream] +
		`,"tools":[{"name":"read_file","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}]` +
		`,"messages":[{"role":"user","content":"hi"}]}`
}

// A GGUF without a tool template refuses Claude Code's tools; the client is
// told why in the Anthropic error shape, streaming or not.
func TestHFAnthropicModelWithoutToolsIsExplained(t *testing.T) {
	for _, stream := range []bool{false, true} {
		fake := &fakeHFDevice{chatStatus: http.StatusBadRequest,
			chatBody: `{"detail":"hf.co/o/m:Q4_K_M does not support tools"}`}
		bridge := newFakeHFBridge(t, fake, "", Config{})
		rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicToolsBody(stream))
		assertAnthropicError(t, rec, http.StatusBadRequest, "invalid_request_error")
		assertErrorMentions(t, rec, hfTestModel, "tool calling")
	}
}
