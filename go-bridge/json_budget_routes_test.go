package main

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// jsonValuesTestLimit is the limit the route tests set; manyValuesChat has
// more values than that and fewValuesChat fewer.
const jsonValuesTestLimit = 200

func manyValuesChat() string {
	return `{"model":"test-model","messages":[` + strings.Repeat(`{},`, 300) + `{"role":"user","content":"hi"}]}`
}

func fewValuesChat() string {
	return `{"model":"test-model","messages":[` + strings.Repeat(`{"role":"user","content":"turn"},`, 20) + `{"role":"user","content":"hi"}]}`
}

func manyValuesResponses() string {
	return `{"model":"test-model","input":"hi","metadata":[` + strings.Repeat(`1,`, 300) + `1]}`
}

func (u *bodyLimitUpstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.bodies)
}

func postJSONValuesRoute(bridge *Bridge, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec
}

func jsonValuesTestBridge(t *testing.T, upstreamURL string, cfg Config) *Bridge {
	t.Helper()
	cfg.OpenAIUpstream = upstreamURL + "/v1"
	cfg.AnthropicUp = upstreamURL
	cfg.MaxContextChars = 48000
	cfg.MaxJSONValues = jsonValuesTestLimit
	return newRouteTestBridge(t, cfg)
}

func assertTooManyJSONValues(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("%s: status = %d, want 413: %s", what, rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "request_too_large")
	if !strings.Contains(rec.Body.String(), "JSON values") {
		t.Fatalf("%s: the reply does not say why: %s", what, rec.Body.String())
	}
}

func TestProxyRefusesTooManyJSONValuesBeforeForwarding(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := jsonValuesTestBridge(t, server.URL, Config{ResponsesMode: "translate"})

	assertTooManyJSONValues(t, postJSONValuesRoute(bridge, "/v1/chat/completions", manyValuesChat()), "chat")
	assertTooManyJSONValues(t, postJSONValuesRoute(bridge, "/v1/responses", manyValuesResponses()), "responses")
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}

	rec := postJSONValuesRoute(bridge, "/v1/chat/completions", fewValuesChat())
	if rec.Code != http.StatusOK || upstream.count() != 1 {
		t.Fatalf("a chat within the limit: status = %d, upstream requests = %d: %s", rec.Code, upstream.count(), rec.Body.String())
	}
}

// The router's setting: a 1 MiB body cap, so the derived limit is 65536.
// A body of nothing but empty messages fits the cap with about 349,000 values.
func TestDerivedLimitRefusesAOneMiBBodyOfEmptyMessages(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1", MaxContextChars: 48000, MaxBodyBytes: 1 << 20})
	body := `{"model":"test-model","messages":[` + strings.Repeat(`{},`, (1<<20-64)/3) + `{}]}`

	assertTooManyJSONValues(t, postJSONValuesRoute(bridge, "/v1/chat/completions", body), "1 MiB of empty messages")
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
}

func TestAnthropicMessagesRefuseTooManyJSONValuesInTheAnthropicShape(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := jsonValuesTestBridge(t, server.URL, Config{})

	rec := postJSONValuesRoute(bridge, "/anthropic/v1/messages", manyValuesChat())
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	assertAnthropicErrorType(t, rec.Body.Bytes(), "request_too_large")
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
}

// The web-tools handler decides between the agent and the proxy by decoding
// the body, so the value check must come first: a body over the limit is
// refused without that decode, which costs many times the body size. Route
// mode auto, because a client in mode local gets no web tools.
func TestWebToolsChatRefusesTooManyJSONValues(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := jsonValuesTestBridge(t, server.URL, Config{WebTools: true})
	client := bridge.clientTokenName(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	setTestRouteMode(t, bridge, client, routeModeAuto)
	body := `{"model":"test-model","messages":[` + strings.Repeat(`{},`, 512*1024/3) + `{}]}`

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	rec := postJSONValuesRoute(bridge, "/v1/chat/completions", body)
	runtime.ReadMemStats(&after)
	assertTooManyJSONValues(t, rec, "web tools chat")
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
	// Reading the body takes about 2.5 MiB; decoding its 174,000 empty objects
	// takes more than 6 MiB on 32-bit and more than 10 MiB on 64-bit.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("the refusal allocated %d bytes for a %d-byte body, want at most 4 MiB", allocated, len(body))
	}
}

func TestAgentChatRefusesTooManyJSONValues(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := jsonValuesTestBridge(t, server.URL, Config{})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	bridge.handleTiinyAgentChat(rec, req, []byte(manyValuesChat()), "web")
	assertTooManyJSONValues(t, rec, "agent chat")
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
}

func TestTelegramAsyncJobRefusesTooManyJSONValues(t *testing.T) {
	resetTelegramAsyncSlots(t)
	telegram := &telegramCapture{}
	useTelegramClient(t, telegram.client())
	bridge := newTelegramMediaBridge(t, tgMediaDevice(nil))
	bridge.cfg.MaxJSONValues = jsonValuesTestLimit

	assertTooManyJSONValues(t, postAsyncTelegramJob(bridge, manyValuesChat()), "detached Telegram job")
	waitTelegramAsyncIdle(t)
}

func TestMCPRefusesTooManyJSONValues(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", MaxJSONValues: jsonValuesTestLimit})
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"items":[` +
		strings.Repeat(`1,`, 300) + `1]}}`

	assertTooManyJSONValues(t, postMCP(bridge, body), "MCP")
	rec := postMCP(bridge, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("a small MCP request: status = %d: %s", rec.Code, rec.Body.String())
	}
}

// The value check is a single pass over a body that is already in memory, so
// it adds no noticeable time to an ordinary request.
func TestJSONValueCheckIsCheapOnALargeOrdinaryBody(t *testing.T) {
	body := []byte(`{"messages":[` + strings.Repeat(`{"role":"user","content":"`+strings.Repeat("word ", 40)+`"},`, 4000) + `{}]}`)
	start := time.Now()
	for i := 0; i < 10; i++ {
		if jsonValueCountExceeds(body, 65536) {
			t.Fatal("an ordinary chat must stay within the limit")
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ten checks of a %d-byte body took %v", len(body), elapsed)
	}
}

// The admin chat with a Hugging Face model decodes up to 1 MiB of messages
// into maps, so it counts the values first like the inference routes.
func TestRouterHFOllamaChatRefusesTooManyJSONValues(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{MaxJSONValues: jsonValuesTestLimit})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/router/hf/ollama/chat", strings.NewReader(manyValuesChat())))
	assertTooManyJSONValues(t, rec, "HF Ollama chat")
}
