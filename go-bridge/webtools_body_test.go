package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const webToolsToolBody = `{"model":"test-model","tools":[{"type":"function","function":{"name":"f","parameters":{}}}],` +
	`"messages":[{"role":"user","content":"hi"}]}`

// webToolsTestBridge sends /v1/chat/completions through handleChatWithWebTools:
// web tools on, and the test client in auto route mode (local mode would
// force local egress and skip the web tools).
func webToolsTestBridge(t *testing.T, upstreamURL string) *Bridge {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: upstreamURL + "/v1",
		AnthropicUp:    upstreamURL,
		WebTools:       true,
		MaxBodyBytes:   8192,
	})
	client := bridge.clientTokenName(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	setTestRouteMode(t, bridge, client, routeModeAuto)
	return bridge
}

// countProxyBodyReads counts how often the proxy pipeline reads a client body.
func countProxyBodyReads(t *testing.T) *int {
	t.Helper()
	count := 0
	previous := readProxyRequestBody
	readProxyRequestBody = func(body io.Reader, declared int64) ([]byte, error) {
		count++
		return previous(body, declared)
	}
	t.Cleanup(func() { readProxyRequestBody = previous })
	return &count
}

// A chat request with its own tools, queued behind a running one, is not read
// before it gets the inference slot.
func TestWebToolsChatBodyWaitsForTheInferenceSlot(t *testing.T) {
	server, entered, release := blockingChatUpstream(t)
	bridge := webToolsTestBridge(t, server.URL)
	var done sync.WaitGroup
	serve := func(req *http.Request) {
		defer done.Done()
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d: %s", rec.Code, rec.Body.String())
		}
	}
	done.Add(2)
	go serve(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(webToolsToolBody)))
	waitForSignal(t, "the first request at the upstream", entered)
	recorder := newReadRecorder(webToolsToolBody)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", recorder)
	req.ContentLength = int64(len(webToolsToolBody))
	go serve(req)
	time.Sleep(400 * time.Millisecond)
	early := recorder.wasRead()
	close(release)
	done.Wait()
	if early {
		t.Fatal("the web-tools chat body was read while the inference slot was busy")
	}
}

// The bytes the web-tools handler read are handed to the proxy, which does
// not read a second copy of them.
func TestWebToolsChatBodyIsHandedToTheProxyOnce(t *testing.T) {
	// A tool request is rewritten by the tool guardrail; invalid JSON is not.
	for body, want := range map[string]string{webToolsToolBody: `"content":"hi"`, `{"model":`: `{"model":`} {
		upstream, server := newBodyLimitUpstream(t)
		bridge := webToolsTestBridge(t, server.URL)
		reads := countProxyBodyReads(t)
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		if rec.Code != http.StatusOK || !strings.Contains(string(upstream.last(t)), want) {
			t.Fatalf("body %q: status = %d, forwarded = %q", body, rec.Code, upstream.last(t))
		}
		if *reads != 0 {
			t.Fatalf("body %q: the proxy read the body again (%d reads)", body, *reads)
		}
	}
}

// The Anthropic passthrough of a body without messages hands its bytes to
// the proxy as well.
func TestAnthropicPassthroughBodyIsHandedToTheProxyOnce(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1", AnthropicUp: server.URL})
	reads := countProxyBodyReads(t)
	body := `{"model":"test-model","prompt":"hi"}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(body)))
	if rec.Code != http.StatusOK || string(upstream.last(t)) != body {
		t.Fatalf("status = %d, forwarded = %q, reply = %s", rec.Code, upstream.last(t), rec.Body.String())
	}
	if *reads != 0 {
		t.Fatalf("the proxy read the body again (%d reads)", *reads)
	}
}
