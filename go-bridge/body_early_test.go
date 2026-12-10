package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// serveWithin runs one request and fails when it has not answered in time.
func serveWithin(t *testing.T, bridge *Bridge, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridge.ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		return rec
	case <-time.After(3 * time.Second):
		t.Fatalf("%s waited instead of answering at once", req.URL.Path)
		return nil
	}
}

func overCapRequest(path string, limit int) *http.Request {
	body := `{"model":"test-model","messages":[{"role":"user","content":"` + strings.Repeat("x", limit) + `"}]}`
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.ContentLength = int64(len(body))
	return req
}

// A body whose Content-Length is already over the cap is refused at once,
// not after waiting for the body budget or the inference slot.
func TestDeclaredOverCapBodyGets413WithoutWaiting(t *testing.T) {
	const limit = 2048
	bridge := newRouteTestBridge(t, Config{ResponsesMode: "translate", MaxBodyBytes: limit})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	releaseBudget, ok := bridge.bodyBudget.acquire(ctx, limit)
	if !ok {
		t.Fatal("could not take the body budget")
	}
	t.Cleanup(releaseBudget)
	releaseSlot, ok := bridge.acquireInferenceSlot(ctx)
	if !ok {
		t.Fatal("could not take the inference slot")
	}
	t.Cleanup(releaseSlot)
	for _, path := range []string{"/anthropic/v1/messages", "/v1/responses", "/v1/chat/completions"} {
		rec := serveWithin(t, bridge, overCapRequest(path, limit))
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request_too_large") {
			t.Fatalf("%s: status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
	}
	anthropic := serveWithin(t, bridge, overCapRequest("/anthropic/v1/messages", limit))
	if !strings.Contains(anthropic.Body.String(), `"type":"error"`) {
		t.Fatalf("/anthropic/* must answer in the Anthropic error shape: %s", anthropic.Body.String())
	}
}

// A claude-* request sent on to the cloud gives its body budget back once the
// cloud has the request, not when the reply has been streamed.
func TestAnthropicCloudPassthroughReturnsTheBudgetOnceSent(t *testing.T) {
	headers := make(chan struct{})
	finish := make(chan struct{})
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(headers)
		<-finish
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	t.Cleanup(cloud.Close)
	t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloud.URL)
	t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "upstream-test-key")
	bridge := newRouteTestBridge(t, Config{ClientTokens: "claude=claude-token:cloud=true", MaxBodyBytes: 8192})
	setTestRouteMode(t, bridge, "claude", routeModeAuto)
	body := `{"model":"claude-sonnet-4-20250514","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"` +
		strings.Repeat("x", 2048) + `"}]}`
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		done <- authTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages", body, "claude-token", "192.168.1.130:40000")
	}()
	waitForSignal(t, "the cloud reply headers", headers)
	deadline := time.Now().Add(2 * time.Second)
	for bridge.bodyBudget.inUse() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	inUse := bridge.bodyBudget.inUse()
	close(finish)
	rec := <-done
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if inUse != 0 {
		t.Fatalf("%d bytes of body budget still held while the cloud reply streams", inUse)
	}
}
