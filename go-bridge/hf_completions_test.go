package main

import (
	"net/http"
	"strings"
	"testing"
)

// hfCompletionBody is a legacy OpenAI completions request for the hf.co
// test model.
const hfCompletionBody = `{"model":"` + hfTestModel + `","prompt":"hi"}`

// POST /v1/completions for an hf.co/ model reaches the OpenWebUI backend's
// Ollama (/ollama/v1/completions) signed with the OpenWebUI session, not the
// native runtime, and the device token never goes to OpenWebUI.
func TestHFCompletionsReachOpenWebUI(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/completions", hfCompletionBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := fake.seen("/v1/completions"); len(got) != 0 {
		t.Fatalf("hf.co completion went to the native runtime %d times", len(got))
	}
	if leak := fake.deviceTokenLeak(); leak != "" {
		t.Fatalf("OpenWebUI path %s received the device token", leak)
	}
}

func TestHFCompletionsSignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/completions", hfCompletionBody)
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
	if got := fake.seen("/ollama/v1/completions"); len(got) != 0 {
		t.Fatalf("completion was forwarded %d times without an OpenWebUI session", len(got))
	}
}

func TestHFCompletionsNotPulledSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/completions", hfCompletionBody)
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	assertErrorMentions(t, rec, "hf-pull")
}
