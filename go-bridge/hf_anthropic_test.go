package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func hfAnthropicBody(stream bool) string {
	return `{"model":"` + hfTestModel + `","max_tokens":32,"stream":` + map[bool]string{true: "true", false: "false"}[stream] +
		`,"messages":[{"role":"user","content":"hi"}]}`
}

// assertAnthropicError checks the Anthropic error shape, its status and type.
func assertAnthropicError(t *testing.T, rec *httptest.ResponseRecorder, status int, errType string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	var reply struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Type != "error" || reply.Error.Message == "" {
		t.Fatalf("reply is not an Anthropic error: %s", rec.Body.String())
	}
	if reply.Error.Type != errType {
		t.Fatalf("error type = %q, want %q: %s", reply.Error.Type, errType, rec.Body.String())
	}
}

func TestHFAnthropicMessagesReachOpenWebUI(t *testing.T) {
	for _, stream := range []bool{false, true} {
		fake := &fakeHFDevice{}
		bridge := newFakeHFBridge(t, fake, "", Config{})
		rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicBody(stream))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
			t.Fatalf("stream=%v: status = %d: %s", stream, rec.Code, rec.Body.String())
		}
		if leak := fake.deviceTokenLeak(); leak != "" {
			t.Fatalf("OpenWebUI path %s received the device token", leak)
		}
	}
}

// A failed sign-in is not forwarded unsigned: the client gets a 502 that
// names the OpenWebUI backend instead of OpenWebUI's own 401.
func TestHFAnthropicSignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicBody(false))
	assertAnthropicError(t, rec, http.StatusBadGateway, "api_error")
	assertErrorMentions(t, rec, "OpenWebUI backend", "OPENWEBUI_")
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("chat was forwarded %d times without an OpenWebUI session", len(got))
	}
}

func TestHFAnthropicNotPulledSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicBody(true))
	assertAnthropicError(t, rec, http.StatusNotFound, "not_found_error")
	assertErrorMentions(t, rec, "hf-pull")
}

func TestHFAnthropicUnreachableOpenWebUIIsUnavailable(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", OllamaPort: "1",
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password"})
	rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicBody(false))
	assertAnthropicError(t, rec, http.StatusServiceUnavailable, "api_error")
	assertErrorMentions(t, rec, "not reachable")
}

// An expired OpenWebUI session is renewed once and the request sent again.
func TestHFAnthropicRenewsExpiredSession(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	bridge.owuiSessionToken = "expired-session"
	rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", hfAnthropicBody(false))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "HFOK") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 2 {
		t.Fatalf("chat sent %d times, want 2 (refused, then renewed)", len(got))
	}
}
