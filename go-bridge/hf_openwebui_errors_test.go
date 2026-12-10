package main

import (
	"net/http"
	"testing"
)

// A failed OpenWebUI sign-in names the backend and what to check, so it does
// not read like a bad bridge token.
func TestHFChatSignInFailureSaysWhatToCheck(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
	assertErrorMentions(t, rec, "OpenWebUI backend", "OPENWEBUI_", "openwebui_auth_ok")
	if leak := fake.deviceTokenLeak(); leak != "" {
		t.Fatalf("OpenWebUI path %s received the device token", leak)
	}
}

// An OpenWebUI backend that cannot be reached is a 503 that says so, not a
// sign-in failure.
func TestHFChatUnreachableOpenWebUIIsUnavailable(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", OllamaPort: "1",
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password"})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
	assertErrorMentions(t, rec, "OpenWebUI", "hf.co/")
}

// A stopped OpenWebUI webapp is started before an hf.co/ chat is signed.
func TestHFChatStartsStoppedOpenWebUI(t *testing.T) {
	fake := &fakeHFDevice{tagsAfter: 1}
	bridge := newFakeHFBridge(t, fake, "localhost", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.seen("/api/v1/webapp/start")) != 1 {
		t.Fatal("the stopped OpenWebUI webapp was not started")
	}
}

// When the webapp cannot be started the client gets a 503 that says so.
func TestHFChatOpenWebUIStartFailureIsUnavailable(t *testing.T) {
	fake := &fakeHFDevice{tagsStatus: http.StatusBadGateway, startStatus: http.StatusInternalServerError}
	bridge := newFakeHFBridge(t, fake, "localhost", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("chat was sent %d times to a stopped OpenWebUI", len(got))
	}
}
