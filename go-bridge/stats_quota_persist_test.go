package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A client with a tpd= quota may be too small to make it into a full
// counters file; its used quota must survive a restart anyway.
func TestClientQuotaSurvivesARestartWhenTheClientIsNotSaved(t *testing.T) {
	useStatsStateDir(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer upstream.Close()
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	previousNow := quotaNow
	quotaNow = func() time.Time { return clock }
	t.Cleanup(func() { quotaNow = previousNow })
	newQuotaBridge := func() *Bridge {
		bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", ClientTokens: "ci-quota=quota-token:tpd=100"})
		bridge.tokens.now = func() time.Time { return clock }
		return bridge
	}
	status := func(bridge *Bridge) int {
		return authTestRequest(bridge, http.MethodGet, "/v1/models", "", "quota-token", "192.168.1.70:40000").Code
	}

	first := newQuotaBridge()
	if got := status(first); got != http.StatusOK {
		t.Fatalf("first request = %d", got)
	}
	first.tokens.RecordClientUsageFromBytes("ci-quota", []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`))
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("%03d-%s", i, strings.Repeat("x", 110))
		first.tokens.RecordClientUsageFromBytes(name, []byte(`{"usage":{"prompt_tokens":500000000000,"completion_tokens":500000000000}}`))
	}
	if got := status(first); got != http.StatusTooManyRequests {
		t.Fatalf("after using the daily quota = %d, want 429", got)
	}
	first.tokens.SavePersisted("shutdown")

	quotaMu.Lock()
	quotaBuckets = map[string]*clientQuotaBucket{}
	quotaMu.Unlock()
	clock = clock.Add(time.Hour)
	second := newQuotaBridge()
	if !second.tokens.LoadPersisted() {
		t.Fatal("the counters were not loaded")
	}
	if got := status(second); got != http.StatusTooManyRequests {
		t.Fatalf("after a restart = %d, want 429 (the used daily quota must survive)", got)
	}
}
