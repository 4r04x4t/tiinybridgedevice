package main

import (
	"net/http"
	"strings"
	"testing"
)

// Ollama's own API (/ollama/api/chat, /ollama/api/generate) reaches an
// hf.co/ model in the OpenWebUI backend's Ollama, signed with its session.
func TestHFOllamaNativeAPIReachesOpenWebUI(t *testing.T) {
	bodies := map[string]string{
		"/ollama/api/chat":     `{"model":"` + hfTestModel + `","stream":false,"messages":[{"role":"user","content":"hi"}]}`,
		"/ollama/api/generate": `{"model":"` + hfTestModel + `","stream":false,"prompt":"hi"}`,
	}
	for path, body := range bodies {
		fake := &fakeHFDevice{}
		bridge := newFakeHFBridge(t, fake, "", Config{})
		rec := serveBridge(bridge, http.MethodPost, path, body)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
			t.Fatalf("%s: status = %d: %s", path, rec.Code, rec.Body.String())
		}
		if leak := fake.deviceTokenLeak(); leak != "" {
			t.Fatalf("%s: OpenWebUI path %s received the device token", path, leak)
		}
	}
}

func TestHFOllamaNativeAPISignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/ollama/api/chat",
		`{"model":"`+hfTestModel+`","messages":[{"role":"user","content":"hi"}]}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
}
