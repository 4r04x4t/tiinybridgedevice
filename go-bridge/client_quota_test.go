package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientDailyTokenQuotaResetsEachDay(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: upstream.URL + "/v1",
		ClientTokens:   "ci-quota=quota-token:tpd=100",
	})
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	previousNow := quotaNow
	quotaNow = func() time.Time { return now }
	t.Cleanup(func() {
		quotaNow = previousNow
		quotaMu.Lock()
		delete(quotaBuckets, "ci-quota")
		quotaMu.Unlock()
	})
	use := func(tokens string) {
		bridge.tokens.RecordClientUsageFromBytes("ci-quota", []byte(`{"usage":{"prompt_tokens":`+tokens+`,"completion_tokens":0,"total_tokens":`+tokens+`}}`))
	}
	status := func() int {
		return authTestRequest(bridge, http.MethodGet, "/v1/models", "", "quota-token", "192.168.1.70:40000").Code
	}

	if got := status(); got != http.StatusOK {
		t.Fatalf("first request = %d", got)
	}
	use("100")
	if got := status(); got != http.StatusTooManyRequests {
		t.Fatalf("after using the daily quota = %d, want 429", got)
	}
	now = now.Add(25 * time.Hour)
	if got := status(); got != http.StatusOK {
		t.Fatalf("next day = %d, want 200 (quota must reset)", got)
	}
	use("60")
	if got := status(); got != http.StatusOK {
		t.Fatalf("after 60 of 100 tokens on day two = %d", got)
	}
	use("40")
	if got := status(); got != http.StatusTooManyRequests {
		t.Fatalf("after 100 tokens on day two = %d, want 429", got)
	}
}
