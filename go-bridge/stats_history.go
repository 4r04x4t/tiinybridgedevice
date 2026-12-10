package main

import (
	"net/http"
	"time"
)

// The usage history keeps fixed rings of hourly and daily buckets (UTC), so
// its memory never grows: 83 buckets of six int64 values, about 4 KB.
const (
	usageHourBuckets = 48
	usageDayBuckets  = 35
	usageHourSeconds = int64(time.Hour / time.Second)
	usageDaySeconds  = 24 * usageHourSeconds

	usageRangeHours = "hours"
	usageRangeDays  = "days"
)

// usageCounts is one bucket of the usage history. Start is the Unix time (UTC)
// at which the bucket begins; a slot whose Start is not the expected one holds
// an older period and reads as empty.
type usageCounts struct {
	Start             int64
	Requests          int64
	LocalTokens       int64
	CloudInputTokens  int64
	CloudOutputTokens int64
	Errors            int64
}

type usageHistory struct {
	hours [usageHourBuckets]usageCounts
	days  [usageDayBuckets]usageCounts
}

// add counts delta in the hour and the day that hold now. Usage while the
// clock is unset (1970 on a router without a battery clock) is not filed, so
// it cannot overwrite a saved hour or day.
func (h *usageHistory) add(now time.Time, delta usageCounts) {
	if !statsClockSet(now) {
		return
	}
	unix := now.Unix()
	addToUsageRing(h.hours[:], unix, usageHourSeconds, delta)
	addToUsageRing(h.days[:], unix, usageDaySeconds, delta)
}

func usageBucketStart(unix, width int64) int64 {
	start := unix - unix%width
	if unix < 0 && unix%width != 0 {
		start -= width
	}
	return start
}

func usageRingIndex(start, width int64, size int) int {
	index := (start / width) % int64(size)
	if index < 0 {
		index += int64(size)
	}
	return int(index)
}

func addToUsageRing(ring []usageCounts, unix, width int64, delta usageCounts) {
	start := usageBucketStart(unix, width)
	slot := &ring[usageRingIndex(start, width, len(ring))]
	if slot.Start != start {
		*slot = usageCounts{Start: start}
	}
	slot.Requests += delta.Requests
	slot.LocalTokens += delta.LocalTokens
	slot.CloudInputTokens += delta.CloudInputTokens
	slot.CloudOutputTokens += delta.CloudOutputTokens
	slot.Errors += delta.Errors
}

// usageRingWindow returns every bucket of the window that ends with the one
// holding now, oldest first. Periods without a recorded bucket are zero.
func usageRingWindow(ring []usageCounts, unix, width int64) []usageCounts {
	current := usageBucketStart(unix, width)
	out := make([]usageCounts, len(ring))
	for i := range out {
		start := current - int64(len(ring)-1-i)*width
		slot := ring[usageRingIndex(start, width, len(ring))]
		if slot.Start != start {
			slot = usageCounts{Start: start}
		}
		out[i] = slot
	}
	return out
}

// UsageHistory returns the hourly (usageRangeHours) or daily buckets, oldest
// first, ending with the current hour or day. Any other range returns nil.
func (s *TokenStats) UsageHistory(rangeName string) []usageCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	unix := s.clock().Unix()
	switch rangeName {
	case usageRangeHours:
		return usageRingWindow(s.history.hours[:], unix, usageHourSeconds)
	case usageRangeDays:
		return usageRingWindow(s.history.days[:], unix, usageDaySeconds)
	}
	return nil
}

// RecordUpstreamError counts an error reply from the device or a cloud
// provider in the usage history.
func (s *TokenStats) RecordUpstreamError() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.history.add(s.clock(), usageCounts{Errors: 1})
	s.mu.Unlock()
}

// recordErrorReply counts a JSON reply without usage that carries an error
// object. "error": null, as a successful Responses object has, is not one.
func (s *TokenStats) recordErrorReply(parsed map[string]any) {
	if parsed["error"] != nil {
		s.RecordUpstreamError()
	}
}

type usageBucketJSON struct {
	Start             string `json:"start"`
	Requests          int64  `json:"requests"`
	LocalTokens       int64  `json:"local_tokens"`
	CloudInputTokens  int64  `json:"cloud_input_tokens"`
	CloudOutputTokens int64  `json:"cloud_output_tokens"`
	Errors            int64  `json:"errors"`
}

type usageHistoryJSON struct {
	Range         string            `json:"range"`
	BucketSeconds int64             `json:"bucket_seconds"`
	Buckets       []usageBucketJSON `json:"buckets"`
}

func usageHistoryReply(rangeName string, buckets []usageCounts) usageHistoryJSON {
	reply := usageHistoryJSON{Range: rangeName, BucketSeconds: usageDaySeconds, Buckets: make([]usageBucketJSON, len(buckets))}
	if rangeName == usageRangeHours {
		reply.BucketSeconds = usageHourSeconds
	}
	for i, b := range buckets {
		reply.Buckets[i] = usageBucketJSON{
			Start:    time.Unix(b.Start, 0).UTC().Format(time.RFC3339),
			Requests: b.Requests, LocalTokens: b.LocalTokens, Errors: b.Errors,
			CloudInputTokens: b.CloudInputTokens, CloudOutputTokens: b.CloudOutputTokens,
		}
	}
	return reply
}

// handleStatsHistory serves GET /stats/history?range=hours|days (default
// days): the usage buckets of the last 48 hours or 35 days, oldest first. It
// is a public metadata route, gated exactly like /stats.
func (b *Bridge) handleStatsHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeMethodNotAllowed(w, "GET, HEAD")
		return
	}
	rangeName := r.URL.Query().Get("range")
	if rangeName == "" {
		rangeName = usageRangeDays
	}
	buckets := b.tokens.UsageHistory(rangeName)
	if buckets == nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_range", "range must be hours or days")
		return
	}
	writeJSON(w, http.StatusOK, usageHistoryReply(rangeName, buckets))
}
