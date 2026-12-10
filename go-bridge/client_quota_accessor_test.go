package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTokenStatsClientTotalReadsTheClientCounter(t *testing.T) {
	stats := &TokenStats{}
	stats.RecordClientUsageFromBytes("alpha", []byte(`{"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`))
	stats.RecordClientUsageFromBytes("beta", []byte(`{"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
	stats.RecordClientCloudUsage("alpha", 1000, 2000)

	if got := stats.ClientTotal("alpha"); got != 42 {
		t.Fatalf("ClientTotal(alpha) = %d, want 42 (local total, not the cloud counter)", got)
	}
	clients, _ := stats.SnapshotWithClients()["clients"].(map[string]ClientUsage)
	for _, name := range []string{"alpha", "beta", "missing"} {
		if got, want := stats.ClientTotal(name), clients[name].TotalTokens; got != want {
			t.Fatalf("ClientTotal(%s) = %d, snapshot says %d", name, got, want)
		}
	}
	var none *TokenStats
	if got := none.ClientTotal("alpha"); got != 0 {
		t.Fatalf("nil stats ClientTotal = %d, want 0", got)
	}
}

// The quota check runs on every request of a limited token; it must read the
// client's counter directly instead of building the whole stats snapshot
// (which reads the stats clock, formats dates and does float USD maths).
func TestClientQuotaCheckDoesNotBuildTheStatsSnapshot(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{ClientTokens: "ci-quota-direct=quota-direct-token:tpd=100:rpm=50"})
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	previousNow := quotaNow
	quotaNow = func() time.Time { return now }
	t.Cleanup(func() {
		quotaNow = previousNow
		quotaMu.Lock()
		delete(quotaBuckets, "ci-quota-direct")
		quotaMu.Unlock()
	})
	clockReads := 0
	bridge.tokens.now = func() time.Time { clockReads++; return now }
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer quota-direct-token")
	check := func() bool {
		clockReads = 0
		allowed, _ := bridge.checkClientQuota(request)
		if clockReads != 0 {
			t.Fatalf("quota check read the stats clock %d times: it built the stats snapshot", clockReads)
		}
		return allowed
	}

	if !check() {
		t.Fatal("first request refused")
	}
	bridge.tokens.RecordClientUsageFromBytes("ci-quota-direct", []byte(`{"usage":{"prompt_tokens":99,"completion_tokens":0,"total_tokens":99}}`))
	if !check() {
		t.Fatal("request after 99 of 100 tokens refused")
	}
	bridge.tokens.RecordClientUsageFromBytes("ci-quota-direct", []byte(`{"usage":{"prompt_tokens":1,"completion_tokens":0,"total_tokens":1}}`))
	if allowed, reason := bridge.checkClientQuota(request); allowed || reason != "client daily token quota exceeded" {
		t.Fatalf("after 100 of 100 tokens = %v %q, want refused for the daily quota", allowed, reason)
	}
}
