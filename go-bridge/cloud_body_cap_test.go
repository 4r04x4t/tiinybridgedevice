package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// cloudCapFixture is a bridge whose client "claude" is in cloud route mode,
// with a body cap far below the cloud bodies sent through it.
type cloudCapFixture struct {
	bridge   *Bridge
	received *atomic.Int64
}

func newCloudCapFixture(t *testing.T, limit int64) cloudCapFixture {
	t.Helper()
	var received atomic.Int64
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		received.Add(n)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"m"}`)
	}))
	t.Cleanup(cloud.Close)
	bridge := newRouteTestBridge(t, Config{
		ClientTokens:           "claude=claude-token:cloud=true",
		CloudAnthropicUpstream: cloud.URL, CloudAnthropicAPIKey: "cloud-key",
		CloudOpenAIUpstream: cloud.URL, CloudOpenAIAPIKey: "cloud-key",
		MaxBodyBytes: limit,
	})
	setTestRouteMode(t, bridge, "claude", routeModeCloud)
	return cloudCapFixture{bridge: bridge, received: &received}
}

// send posts body; chunked hides its length, as a chunked upload does.
func (f cloudCapFixture) send(path, body string, chunked bool) *httptest.ResponseRecorder {
	var reader io.Reader = strings.NewReader(body)
	if chunked {
		reader = io.MultiReader(reader)
	}
	req := httptest.NewRequest(http.MethodPost, path, reader)
	req.Header.Set("Authorization", "Bearer claude-token")
	rec := httptest.NewRecorder()
	f.bridge.ServeHTTP(rec, req)
	return rec
}

func cloudChatBody(size int) string {
	return `{"stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("a", size) + `"}]}`
}

// The OpenAI chat cloud route reads its body to add stream usage, so the cap
// applies there, and going past it answers 413 like every other route.
func TestBufferedCloudRouteOverTheCapGets413(t *testing.T) {
	fixture := newCloudCapFixture(t, 1024)
	for _, chunked := range []bool{false, true} {
		rec := fixture.send("/v1/chat/completions", cloudChatBody(4096), chunked)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request_too_large") {
			t.Fatalf("chunked=%v: status = %d, body = %s", chunked, rec.Code, rec.Body.String())
		}
	}
	if fixture.received.Load() != 0 {
		t.Fatalf("the cloud received %d bytes of a refused body", fixture.received.Load())
	}
}

// The Anthropic cloud route streams its body to the cloud without holding
// it, so a cap lowered for memory does not apply there; it keeps 4 MiB.
func TestStreamedCloudRouteKeepsTheBuiltInCap(t *testing.T) {
	fixture := newCloudCapFixture(t, 1024)
	body := cloudChatBody(4096)
	for _, chunked := range []bool{false, true} {
		fixture.received.Store(0)
		rec := fixture.send("/anthropic/v1/messages", body, chunked)
		if rec.Code != http.StatusOK || fixture.received.Load() != int64(len(body)) {
			t.Fatalf("chunked=%v: status = %d, cloud got %d of %d bytes, body = %s",
				chunked, rec.Code, fixture.received.Load(), len(body), rec.Body.String())
		}
	}
}

func TestStreamedCloudRouteOverTheBuiltInCapGets413(t *testing.T) {
	fixture := newCloudCapFixture(t, 1024)
	body := cloudChatBody(int(defaultMaxBodyBytes))
	rec := fixture.send("/anthropic/v1/messages", body, false)
	if rec.Code != http.StatusRequestEntityTooLarge || fixture.received.Load() != 0 {
		t.Fatalf("declared: status = %d, cloud got %d bytes, body = %s", rec.Code, fixture.received.Load(), rec.Body.String())
	}
	rec = fixture.send("/anthropic/v1/messages", body, true)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Fatalf("chunked: status = %d, body = %s", rec.Code, rec.Body.String())
	}
}
