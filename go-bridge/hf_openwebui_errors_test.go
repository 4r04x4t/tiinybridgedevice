package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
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
	bridge := newFakeHFBridge(t, fake, "127.0.0.2", Config{})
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
	bridge := newFakeHFBridge(t, fake, "127.0.0.2", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
	if got := fake.seen("/ollama/v1/chat/completions"); len(got) != 0 {
		t.Fatalf("chat was sent %d times to a stopped OpenWebUI", len(got))
	}
}

// hfOllamaRoutes are the routes that hand a request to OpenWebUI's Ollama
// API; all answer a failure of that backend with the documented codes.
var hfOllamaRoutes = []struct{ method, path, body string }{
	{http.MethodGet, "/router/hf/ollama/status", ""},
	{http.MethodGet, "/router/hf/ollama/models", ""},
	{http.MethodPost, "/router/hf/ollama/pull", `{"model":"` + hfTestModel + `","skip_preflight":true}`},
	{http.MethodPost, "/router/hf/ollama/pull", `{"model":"` + hfTestModel + `"}`}, // offline: with the preflight note
	{http.MethodPost, "/router/hf/ollama/chat", hfChatBody(false)},
	{http.MethodDelete, "/router/hf/ollama/delete", `{"model":"` + hfTestModel + `"}`},
	{http.MethodGet, "/router/hf/ollama/ps", ""},
	{http.MethodPost, "/router/hf/ollama/load", `{"model":"` + hfTestModel + `"}`},
}

// A refused OpenWebUI account is a 502 on every /router/hf/ollama/ route. Its
// own 401 reads like a bad bridge token, and the WebUI then asks for one.
func TestHFOllamaRoutesNameAFailedSignIn(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadRequest} {
		for _, route := range hfOllamaRoutes {
			bridge := newFakeHFBridge(t, &fakeHFDevice{signInStatus: status}, "", Config{OfflineMode: true})
			rec := serveLAN(bridge, route.method, route.path, route.body)
			t.Run(fmt.Sprintf("%d%s", status, route.path), func(t *testing.T) {
				assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
				assertErrorMentions(t, rec, "OPENWEBUI_", "openwebui_auth_ok")
			})
		}
	}
}

// A sign-in that gets no answer is a failed sign-in too, not a model that is
// still loading.
func TestHFOllamaRoutesNameASignInTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	base, _ := url.Parse(server.URL)
	for _, route := range hfOllamaRoutes {
		bridge := newRouteTestBridge(t, Config{DeviceIP: base.Host, OllamaPort: base.Port(), OfflineMode: true, Timeout: 100 * time.Millisecond,
			OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret})
		rec := serveLAN(bridge, route.method, route.path, route.body)
		t.Run(route.path, func(t *testing.T) {
			assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
		})
	}
}

// A backend that does not answer, a missing account and a missing Tiiny
// address are all 503 openwebui_unavailable, and the text says so once.
func TestHFOllamaRoutesNameAnUnavailableBackend(t *testing.T) {
	account := Config{OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret}
	down, noAccount, noAddress := account, Config{}, account
	down.DeviceIP, down.OllamaPort = "127.0.0.1:1", "1"
	noAccount.DeviceIP, noAccount.OllamaPort = "127.0.0.1:1", "1"
	for name, cfg := range map[string]Config{"down": down, "no account": noAccount, "no address": noAddress} {
		cfg.OfflineMode = true
		for _, signedIn := range []bool{false, true} {
			for _, route := range hfOllamaRoutes {
				bridge := newRouteTestBridge(t, cfg)
				if signedIn {
					bridge.owuiSessionToken = "owui-session" // the request itself finds nobody
				}
				rec := serveLAN(bridge, route.method, route.path, route.body)
				t.Run(fmt.Sprintf("%s/signed in %v%s", name, signedIn, route.path), func(t *testing.T) {
					assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "openwebui_unavailable")
					if got := strings.Count(rec.Body.String(), "is not reachable"); got != 1 {
						t.Fatalf("the message says it %d times: %s", got, rec.Body.String())
					}
				})
			}
		}
	}
}
