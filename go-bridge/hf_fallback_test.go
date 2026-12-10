package main

import (
	"net/http"
	"strings"
	"testing"
)

func newHFFallbackBridge(t *testing.T, fake *fakeHFDevice) *Bridge {
	t.Helper()
	bridge := newFakeHFBridge(t, fake, "", Config{FallbackChain: "Qwen-native>" + hfTestModel})
	bridge.openaiURL = bridge.activeDeviceURL()
	return bridge
}

const nativeChatBody = `{"model":"Qwen-native","messages":[{"role":"user","content":"hi"}]}`

// A fallback to an hf.co/ model is signed for OpenWebUI and does not try to
// start the model on the Tiiny's native runtime, which does not hold it.
func TestHFFallbackIsSignedForOpenWebUI(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newHFFallbackBridge(t, fake)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", nativeChatBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if leak := fake.deviceTokenLeak(); leak != "" {
		t.Fatalf("OpenWebUI path %s received the device token", leak)
	}
	for _, path := range fake.pathsAfter("/v1/chat/completions") {
		if strings.HasPrefix(path, "/api/v1/models") {
			t.Fatalf("the fallback to %s asked the native runtime %s", hfTestModel, path)
		}
	}
}

// A fallback whose OpenWebUI sign-in fails is not sent unsigned.
func TestHFFallbackSignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newHFFallbackBridge(t, fake)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", nativeChatBody)
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("fallback chat was forwarded %d times without an OpenWebUI session", len(got))
	}
}
