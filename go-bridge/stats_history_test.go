package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeStatsClock returns a TokenStats whose clock is the returned pointer.
func fakeStatsClock(start time.Time) (*TokenStats, *time.Time) {
	now := start
	stats := &TokenStats{}
	stats.now = func() time.Time { return now }
	return stats, &now
}

const oneRequestUsage = `{"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`

func TestUsageHistoryKeeps48HoursOldestFirst(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 30, 0, 0, time.UTC)
	stats, now := fakeStatsClock(start)
	for hour := 0; hour < 50; hour++ {
		*now = start.Add(time.Duration(hour) * time.Hour)
		stats.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	}
	hours := stats.UsageHistory(usageRangeHours)
	if len(hours) != usageHourBuckets {
		t.Fatalf("hour buckets = %d, want %d", len(hours), usageHourBuckets)
	}
	wantOldest := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC).Unix()
	if hours[0].Start != wantOldest || hours[47].Start != wantOldest+47*3600 {
		t.Fatalf("hour window = %d..%d, want %d..%d", hours[0].Start, hours[47].Start, wantOldest, wantOldest+47*3600)
	}
	for i, bucket := range hours {
		if bucket.Requests != 1 || bucket.LocalTokens != 7 {
			t.Fatalf("hour %d = %+v, want 1 request and 7 tokens", i, bucket)
		}
	}
}

func TestUsageHistoryKeeps35DaysAndForgetsAGap(t *testing.T) {
	start := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	stats, now := fakeStatsClock(start)
	for day := 0; day < 37; day++ {
		*now = start.AddDate(0, 0, day)
		stats.RecordClientUsageFromBytes("", []byte(oneRequestUsage))
		stats.RecordClientUsageFromBytes("", []byte(oneRequestUsage))
	}
	days := stats.UsageHistory(usageRangeDays)
	if len(days) != usageDayBuckets {
		t.Fatalf("day buckets = %d, want %d", len(days), usageDayBuckets)
	}
	wantOldest := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC).Unix()
	if days[0].Start != wantOldest || days[0].Requests != 2 || days[34].Requests != 2 {
		t.Fatalf("days[0] = %+v days[34] = %+v, want start %d and 2 requests each", days[0], days[34], wantOldest)
	}

	// Ten quiet days later the old buckets are outside the window and read as zero.
	*now = now.AddDate(0, 0, 10)
	days = stats.UsageHistory(usageRangeDays)
	var requests int64
	for _, bucket := range days {
		requests += bucket.Requests
	}
	if requests != 25*2 {
		t.Fatalf("requests in the window after a 10-day gap = %d, want %d", requests, 25*2)
	}
	if hours := stats.UsageHistory(usageRangeHours); hours[47].Requests != 0 {
		t.Fatalf("current hour after the gap = %+v, want empty", hours[47])
	}
}

func TestUsageHistoryCountsCloudTokensAndErrors(t *testing.T) {
	stats, _ := fakeStatsClock(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	stats.RecordClientCloudUsage("claude", 11, 5)
	stats.RecordClientUsageFromBytes("codex", []byte(`{"error":{"message":"model not loaded","type":"server_error"}}`))
	// A Responses object carries "error": null on success: not an error.
	stats.RecordClientUsageFromBytes("codex", []byte(`{"object":"response","error":null}`))
	stats.RecordUpstreamError()

	hours := stats.UsageHistory(usageRangeHours)
	got := hours[len(hours)-1]
	if got.CloudInputTokens != 11 || got.CloudOutputTokens != 5 || got.Errors != 2 || got.Requests != 0 {
		t.Fatalf("current hour = %+v, want cloud 11/5, 2 errors, 0 requests", got)
	}
	days := stats.UsageHistory(usageRangeDays)
	if days[len(days)-1] != (usageCounts{Start: got.Start - 9*3600, CloudInputTokens: 11, CloudOutputTokens: 5, Errors: 2}) {
		t.Fatalf("today = %+v", days[len(days)-1])
	}
}

func TestProxyUpstreamErrorReplyIsCountedInTheHistory(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	bridge.tokens.now = func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }
	reply := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"error":"device busy"}`)),
	}
	rec := httptest.NewRecorder()
	if !bridge.writeProxyErrorResponse(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), reply, time.Now()) {
		t.Fatal("a 502 reply was not handled as an error")
	}
	hours := bridge.tokens.UsageHistory(usageRangeHours)
	if hours[len(hours)-1].Errors != 1 {
		t.Fatalf("current hour = %+v, want 1 error", hours[len(hours)-1])
	}
}

func TestUsageHistoryMemoryIsFixed(t *testing.T) {
	stats, now := fakeStatsClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 0; i < 24*400; i++ {
		*now = now.Add(time.Hour)
		stats.RecordUpstreamError()
	}
	if len(stats.history.hours) != usageHourBuckets || len(stats.history.days) != usageDayBuckets {
		t.Fatalf("ring sizes changed: %d hours, %d days", len(stats.history.hours), len(stats.history.days))
	}
}
