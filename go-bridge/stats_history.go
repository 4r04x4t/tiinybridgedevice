package main

import "time"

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

// add counts delta in the hour and the day that hold now.
func (h *usageHistory) add(now time.Time, delta usageCounts) {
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
