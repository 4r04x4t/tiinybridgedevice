package main

import (
	"net/http"
	"testing"
)

// OpenWebUI's answer for a model that was never pulled.
const owuiNotPulledBody = `{"detail":"Model 'hf.co/o/m:Q4_K_M' was not found"}`

// An hf.co/ model that is not pulled is a 404 model_not_found that says how
// to pull it, not a bare 400 from OpenWebUI.
func TestHFChatNotPulledModelSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	assertErrorMentions(t, rec, hfTestModel, "hf-pull", "/router/hf/ollama/pull")
}

// Ollama's own wording for a missing model is mapped the same way.
func TestHFChatOllamaNotFoundSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusNotFound,
		chatBody: `{"error":{"message":"model \"hf.co/o/m:Q4_K_M\" not found, try pulling it first"}}`}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(true))
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	assertErrorMentions(t, rec, "hf-pull")
}

// A GGUF without a tool template refuses tools; the client is told why.
func TestHFChatModelWithoutToolsIsExplained(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest,
		chatBody: `{"detail":"hf.co/o/m:Q4_K_M does not support tools"}`}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "model_no_tools")
	assertErrorMentions(t, rec, "tool")
}

// Other upstream errors keep their status and the upstream's text.
func TestHFChatOtherUpstreamErrorIsKept(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusInternalServerError, chatBody: `{"detail":"llama runner crashed"}`}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "")
	assertErrorMentions(t, rec, "llama runner crashed")
}

// A signed hf.co/ chat whose OpenWebUI backend stopped answering is a 503
// openwebui_unavailable, not a raw dial error.
func TestHFChatBackendGoneAfterSignInIsUnavailable(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", OllamaPort: "1"})
	bridge.owuiSessionToken = "owui-session"
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
}
