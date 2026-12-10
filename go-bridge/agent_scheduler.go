package main

import (
	"fmt"
	"strings"
	"time"
)

// maxScheduleUTCOffset is the largest offset in use anywhere (UTC+14).
const maxScheduleUTCOffset = 14 * time.Hour

// parseScheduleUTCOffset reads --schedule-utc-offset ("+01:00", "-05:30").
// The router ships no time zone data, so schedule times use a fixed offset;
// an empty value means UTC.
func parseScheduleUTCOffset(raw string) (*time.Location, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.UTC, nil
	}
	bad := fmt.Errorf("invalid --schedule-utc-offset %q: use +HH:MM or -HH:MM, e.g. +01:00 or -05:30", raw)
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return nil, bad
	}
	for _, i := range []int{1, 2, 4, 5} {
		if s[i] < '0' || s[i] > '9' {
			return nil, bad
		}
	}
	hours := int(s[1]-'0')*10 + int(s[2]-'0')
	minutes := int(s[4]-'0')*10 + int(s[5]-'0')
	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if minutes > 59 || offset > maxScheduleUTCOffset {
		return nil, bad
	}
	if s[0] == '-' {
		offset = -offset
	}
	return time.FixedZone("UTC"+s, int(offset/time.Second)), nil
}

// agentSchedulerEnabled reports --agent-scheduler. The WebUI can switch it at
// run time, so it is read under the state lock.
func (b *Bridge) agentSchedulerEnabled() bool {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.cfg.AgentScheduler
}
