package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func anthropicHeaderRequest(bridge *Bridge, model string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages",
		strings.NewReader(`{"model":"`+model+`","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)))
	return rec
}

func newAnthropicHeaderBridge(t *testing.T, upstreamURL string) *Bridge {
	t.Helper()
	return newRouteTestBridge(t, Config{
		OpenAIUpstream: upstreamURL + "/v1",
		DefaultModel:   "large",
		OfflineMode:    true,
		Timeout:        time.Second,
	})
}

// Smart routing sets X-Tiiny-Served-By while it resolves tiiny-auto; on the
// local Anthropic path an error reply must not keep it.
func TestAnthropicLocalErrorRepliesCarryNoServedBy(t *testing.T) {
	cases := []struct {
		name     string
		upstream int
		want     int
	}{
		{"relayed upstream 400", http.StatusBadRequest, http.StatusBadRequest},
		{"relayed upstream 500", http.StatusInternalServerError, http.StatusInternalServerError},
		{"upstream overloaded", http.StatusTooManyRequests, http.StatusTooManyRequests},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newAnthropicHeaderBridge(t, chatHeaderUpstream(t, tc.upstream).URL)
			assertNoRoutingHeaders(t, anthropicHeaderRequest(bridge, "tiiny-auto"), tc.want)
		})
	}
	t.Run("upstream unreachable", func(t *testing.T) {
		bridge := newAnthropicHeaderBridge(t, "http://127.0.0.1:1")
		assertNoRoutingHeaders(t, anthropicHeaderRequest(bridge, "tiiny-auto"), http.StatusBadGateway)
	})
}

// A model reply names the local model that served it, as on the chat path.
func TestAnthropicLocalModelReplyCarriesServedBy(t *testing.T) {
	bridge := newAnthropicHeaderBridge(t, chatHeaderUpstream(t, http.StatusOK).URL)
	for _, model := range []string{"tiiny-auto", "large"} {
		rec := anthropicHeaderRequest(bridge, model)
		if rec.Code != http.StatusOK || rec.Header().Get("X-Tiiny-Served-By") != "local:large" {
			t.Fatalf("%s: status %d, X-Tiiny-Served-By = %q, want local:large", model, rec.Code, rec.Header().Get("X-Tiiny-Served-By"))
		}
	}
}
