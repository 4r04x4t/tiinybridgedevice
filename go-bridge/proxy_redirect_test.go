package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// redirectingChatUpstream answers the first chat request with the given
// redirect status and records the body that reaches the redirect target.
func redirectingChatUpstream(t *testing.T, status int) (*httptest.Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			_, _ = io.Copy(io.Discard, r.Body)
			http.Redirect(w, r, "/v1/chat/completions-moved", status)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	return server, func() string {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

// A 307 or 308 from the upstream is followed with the same body, as it was
// before the request copies were released early.
func TestProxyFollowsARedirectWithTheBody(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		server, forwarded := redirectingChatUpstream(t, status)
		bridge := newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1"})
		body := `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		if rec.Code != http.StatusOK || forwarded() != body {
			t.Fatalf("redirect %d: status = %d, forwarded = %q, reply = %s", status, rec.Code, forwarded(), rec.Body.String())
		}
	}
}

func TestReleasingBufferServesEveryCopyUntilReleased(t *testing.T) {
	request, release, err := newBufferedUpstreamRequest(httptest.NewRequest(http.MethodPost, "/", nil),
		http.MethodPost, "http://upstream.invalid/", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := io.ReadAll(request.Body)
	_ = request.Body.Close()
	again, err := request.GetBody()
	if err != nil {
		t.Fatalf("GetBody after the first copy was sent: %v", err)
	}
	second, _ := io.ReadAll(again)
	if string(first) != "hello" || string(second) != "hello" {
		t.Fatalf("copies = %q, %q", first, second)
	}
	_ = again.Close()
	release()
	if _, err := request.GetBody(); err == nil {
		t.Fatal("GetBody after release must fail instead of sending an empty body")
	}
}

func TestReleasingBufferWaitsForACopyStillBeingSent(t *testing.T) {
	request, release, err := newBufferedUpstreamRequest(httptest.NewRequest(http.MethodPost, "/", nil),
		http.MethodPost, "http://upstream.invalid/", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(request.Body, head); err != nil {
		t.Fatal(err)
	}
	release()
	rest, err := io.ReadAll(request.Body)
	if err != nil || string(head)+string(rest) != "hello" {
		t.Fatalf("a copy still being sent was cut short: %q%q, %v", head, rest, err)
	}
	_ = request.Body.Close()
	if bufferedUpstreamBodyHeld(request) {
		t.Fatal("the buffer is still held after release and the last copy finished")
	}
}

func bufferedUpstreamBodyHeld(request *http.Request) bool {
	body, ok := request.Body.(*releasingBody)
	return ok && body.buffered()
}
