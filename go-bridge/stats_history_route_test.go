package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type statsHistoryReply struct {
	Range         string `json:"range"`
	BucketSeconds int64  `json:"bucket_seconds"`
	Buckets       []struct {
		Start             string `json:"start"`
		Requests          int64  `json:"requests"`
		LocalTokens       int64  `json:"local_tokens"`
		CloudInputTokens  int64  `json:"cloud_input_tokens"`
		CloudOutputTokens int64  `json:"cloud_output_tokens"`
		Errors            int64  `json:"errors"`
	} `json:"buckets"`
}

func getStatsHistory(t *testing.T, bridge *Bridge, target string) (*httptest.ResponseRecorder, statsHistoryReply) {
	t.Helper()
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	var reply statsHistoryReply
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %v: %s", target, err, rec.Body.String())
		}
	}
	return rec, reply
}

func TestStatsHistoryShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	bridge.tokens.now = func() time.Time { return time.Date(2026, 12, 10, 15, 40, 0, 0, time.UTC) }
	bridge.tokens.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	bridge.tokens.RecordClientCloudUsage("claude", 11, 5)
	bridge.tokens.RecordUpstreamError()

	cases := []struct {
		target, rangeName, lastStart string
		seconds                      int64
		count                        int
	}{
		{"/stats/history", "days", "2026-12-10T00:00:00Z", 86400, usageDayBuckets},
		{"/stats/history?range=days", "days", "2026-12-10T00:00:00Z", 86400, usageDayBuckets},
		{"/stats/history?range=hours", "hours", "2026-12-10T15:00:00Z", 3600, usageHourBuckets},
	}
	for _, tc := range cases {
		rec, reply := getStatsHistory(t, bridge, tc.target)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s: status %d, type %q: %s", tc.target, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
		if reply.Range != tc.rangeName || reply.BucketSeconds != tc.seconds || len(reply.Buckets) != tc.count {
			t.Fatalf("%s: range %q, %d s, %d buckets", tc.target, reply.Range, reply.BucketSeconds, len(reply.Buckets))
		}
		last := reply.Buckets[len(reply.Buckets)-1]
		if last.Start != tc.lastStart || last.Requests != 1 || last.LocalTokens != 7 ||
			last.CloudInputTokens != 11 || last.CloudOutputTokens != 5 || last.Errors != 1 {
			t.Fatalf("%s: last bucket = %+v", tc.target, last)
		}
		if first := reply.Buckets[0]; first.Requests != 0 || first.Start >= last.Start {
			t.Fatalf("%s: first bucket = %+v, want an older empty one", tc.target, first)
		}
	}
}

func TestStatsHistoryRejectsBadInputInTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for _, target := range []string{"/stats/history?range=weeks", "/stats/history?range="} {
		rec, _ := getStatsHistory(t, bridge, target)
		if target == "/stats/history?range=" {
			if rec.Code != http.StatusOK {
				t.Fatalf("an empty range must mean the default: %d", rec.Code)
			}
			continue
		}
		assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_range")
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/stats/history", nil))
	assertOpenAIErrorReply(t, rec, http.StatusMethodNotAllowed, "method_not_allowed")
	if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q", allow)
	}
}

// /stats/history is gated exactly like /stats: both are public metadata
// routes answered before the bridge token check.
func TestStatsHistoryIsGatedLikeStats(t *testing.T) {
	configs := map[string]Config{
		"open":         {},
		"admin token":  {BridgeToken: "test-admin-token"},
		"client token": {BridgeToken: "test-admin-token", ClientTokens: "codex=test-client-token"},
		"kiosk token":  {BridgeToken: "test-admin-token", KioskToken: "test-kiosk-token"},
	}
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			bridge := newRouteTestBridge(t, cfg)
			for _, token := range []string{"", "wrong-token", "test-client-token", "test-kiosk-token", "test-admin-token"} {
				stats := authTestRequest(bridge, http.MethodGet, "/stats", "", token, "203.0.113.9:4000")
				history := authTestRequest(bridge, http.MethodGet, "/stats/history", "", token, "203.0.113.9:4000")
				if stats.Code != history.Code {
					t.Fatalf("token %q: /stats = %d, /stats/history = %d", token, stats.Code, history.Code)
				}
			}
		})
	}
}
