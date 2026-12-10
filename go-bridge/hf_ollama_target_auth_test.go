package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// When the bridge cannot sign in to OpenWebUI, an hf.co/ chat must not be
// forwarded with the device token; the client gets a clear OpenAI error.
func TestChatProxyOpenWebUISignInFailureSendsNoDeviceToken(t *testing.T) {
	fake := newAuthRecordingOpenWebUI(true)
	bridge, _ := newDeviceTokenBridge(t, fake, Config{
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "placeholder-password",
	})
	body := `{"model":"hf.co/o/m:Q4_K_M","messages":[{"role":"user","content":"hi"}]}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if path := fake.openWebUISawDeviceToken(); path != "" {
		t.Fatalf("OpenWebUI path %s received the device token", path)
	}
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("chat was forwarded %d times without an OpenWebUI session", len(got))
	}
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
}
