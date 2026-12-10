package main

import (
	"reflect"
	"testing"
	"time"
)

// A router without a battery clock boots in 1970 until NTP sets the time.

func TestTokenStatsLoadWithAnUnsetClockKeepsTheCloudDay(t *testing.T) {
	useStatsStateDir(t)
	saved, _ := fakeStatsClock(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	saved.RecordClientCloudUsage("claude", 90, 0)
	if got := saved.cloudBudgetThresholds(100); !reflect.DeepEqual(got, []int{80}) {
		t.Fatalf("thresholds before the restart = %v, want [80]", got)
	}
	saved.SavePersisted("shutdown")

	restored, clock := fakeStatsClock(time.Date(1970, 1, 1, 0, 0, 30, 0, time.UTC))
	if !restored.LoadPersisted() {
		t.Fatal("the counters were not loaded")
	}
	if got := restored.cloudBudgetThresholds(100); len(got) != 0 {
		t.Fatalf("thresholds with an unset clock = %v, want none", got)
	}
	restored.RecordClientCloudUsage("claude", 1, 0)

	*clock = time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	restored.RecordClientCloudUsage("claude", 1, 0)
	if got := restored.cloudTotal(); got != 92 {
		t.Fatalf("cloud total after a load with an unset clock = %d, want 92", got)
	}
	if got := restored.cloudBudgetThresholds(100); len(got) != 0 {
		t.Fatalf("the 80%% alert came again after a load with an unset clock: %v", got)
	}
}

func TestUsageHistoryIgnoresAnUnsetClock(t *testing.T) {
	useStatsStateDir(t)
	// A day that falls into slot 0 of both rings, as 1970-01-01 does.
	period := int64(70 * usageDaySeconds)
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).Unix() / period * period
	start := time.Unix(day+1800, 0).UTC()
	saved, _ := fakeStatsClock(start)
	saved.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	saved.RecordClientCloudUsage("codex", 5, 6)
	saved.SavePersisted("shutdown")
	wantHours, wantDays := saved.UsageHistory(usageRangeHours), saved.UsageHistory(usageRangeDays)

	restored, clock := fakeStatsClock(time.Date(1970, 1, 1, 0, 10, 0, 0, time.UTC))
	restored.LoadPersisted()
	restored.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	restored.RecordClientCloudUsage("codex", 5, 6)
	restored.RecordUpstreamError()

	*clock = start
	if got := restored.UsageHistory(usageRangeHours); !reflect.DeepEqual(got, wantHours) {
		t.Fatalf("hourly history after usage with an unset clock:\n got %+v\nwant %+v", got[len(got)-1], wantHours[len(wantHours)-1])
	}
	if got := restored.UsageHistory(usageRangeDays); !reflect.DeepEqual(got, wantDays) {
		t.Fatalf("daily history after usage with an unset clock:\n got %+v\nwant %+v", got[len(got)-1], wantDays[len(wantDays)-1])
	}
}
