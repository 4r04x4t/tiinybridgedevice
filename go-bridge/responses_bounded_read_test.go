package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newResponsesReadTestBridge returns a bridge whose chat upstream answers
// with the given status and body.
func newResponsesReadTestBridge(t *testing.T, status int, body string) *Bridge {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/chat/completions" {
			_, _ = w.Write([]byte(`{"running":["test-model"]}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(upstream.Close)
	return newRouteTestBridge(t, Config{
		OpenAIUpstream: upstream.URL + "/v1",
		ResponsesMode:  "translate",
		OfflineMode:    true,
		Timeout:        2 * time.Second,
	})
}

func responsesReadRequest(bridge *Bridge, stream bool) *httptest.ResponseRecorder {
	body := `{"model":"test-model","input":"hi"}`
	if stream {
		body = `{"model":"test-model","input":"hi","stream":true}`
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)))
	return rec
}

func TestResponsesUpstreamErrorBodyIsBounded(t *testing.T) {
	huge := strings.Repeat("x", 2*maxProxyErrorResponseBytes)
	bridge := newResponsesReadTestBridge(t, http.StatusInternalServerError, huge)

	rec := responsesReadRequest(bridge, false)

	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("status = %d, body starts %.80q", rec.Code, rec.Body.String())
	}
	if got := rec.Body.Len(); got > maxProxyErrorResponseBytes+1024 {
		t.Fatalf("the error reply is %d bytes: the upstream error body was read without a limit", got)
	}
}

func TestResponsesOversizedChatReplyIsRefused(t *testing.T) {
	oversized := `{"choices":[{"message":{"role":"assistant","content":"` +
		strings.Repeat("a", maxProxyJSONResponseBytes) + `"}}]}`
	for _, stream := range []bool{false, true} {
		bridge := newResponsesReadTestBridge(t, http.StatusOK, oversized)

		rec := responsesReadRequest(bridge, stream)

		if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "upstream_response_too_large") {
			t.Fatalf("stream=%v: status = %d, %d body bytes starting %.120q", stream, rec.Code, rec.Body.Len(), rec.Body.String())
		}
		if got := rec.Header().Get("X-Tiiny-Served-By"); got != "" {
			t.Fatalf("stream=%v: the refusal carries X-Tiiny-Served-By %q", stream, got)
		}
	}
}

func TestResponsesChatReplyAtTheLimitIsTranslated(t *testing.T) {
	envelope := `{"choices":[{"message":{"role":"assistant","content":""}}]}`
	atLimit := strings.Replace(envelope, `""`, `"`+strings.Repeat("a", maxProxyJSONResponseBytes-len(envelope))+`"`, 1)
	if len(atLimit) != maxProxyJSONResponseBytes {
		t.Fatalf("test reply is %d bytes, want exactly the limit", len(atLimit))
	}
	bridge := newResponsesReadTestBridge(t, http.StatusOK, atLimit)

	rec := responsesReadRequest(bridge, false)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"object":"response"`) {
		t.Fatalf("status = %d, body starts %.120q", rec.Code, rec.Body.String())
	}
}
