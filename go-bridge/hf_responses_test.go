package main

import (
	"net/http"
	"strings"
	"testing"
)

const hfResponsesBody = `{"model":"` + hfTestModel + `","input":"hi"}`

func TestHFResponsesTranslateReachesOpenWebUI(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{ResponsesMode: "translate"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/responses", hfResponsesBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

// A failed sign-in is not forwarded unsigned: the client gets 502
// openwebui_auth_failed instead of OpenWebUI's own 401.
func TestHFResponsesTranslateSignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{ResponsesMode: "translate"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/responses", hfResponsesBody)
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("chat was forwarded %d times without an OpenWebUI session", len(got))
	}
}

func TestHFResponsesTranslateNotPulledSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}
	bridge := newFakeHFBridge(t, fake, "", Config{ResponsesMode: "translate"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/responses", hfResponsesBody)
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	assertErrorMentions(t, rec, "hf-pull")
}

func TestHFResponsesTranslateUnreachableOpenWebUIIsUnavailable(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", OllamaPort: "1", ResponsesMode: "translate",
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/responses", hfResponsesBody)
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
}

// In passthrough mode an hf.co/ request is still translated: OpenWebUI's
// Ollama only speaks chat completions, so the raw Responses body (input, no
// messages) would be refused.
func TestHFResponsesPassthroughIsTranslatedForHFModels(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{ResponsesMode: "passthrough"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/responses", hfResponsesBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") || !strings.Contains(rec.Body.String(), `"output"`) {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	sent := fake.seen("/ollama/v1/chat/completions")
	if len(sent) != 1 || !strings.Contains(sent[0].body, `"messages"`) {
		t.Fatalf("OpenWebUI got %d chats, want one with messages: %+v", len(sent), sent)
	}
}
