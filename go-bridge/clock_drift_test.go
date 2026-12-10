package main

import (
	"testing"
	"time"
)

// A router without a battery clock restarts from the time of its last saved
// file: sane, but possibly far behind. The bridge sets it from the device
// when the drift is larger than clockDriftLimit.
func TestClockNeedsSetOnlyForAnInsaneOrDriftedClock(t *testing.T) {
	device := time.Date(2026, 12, 10, 12, 20, 0, 0, time.UTC)
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"before 2025", time.Date(2023, 4, 29, 7, 9, 0, 0, time.UTC), true},
		{"49 minutes behind", device.Add(-49 * time.Minute), true},
		{"10 minutes ahead", device.Add(10 * time.Minute), true},
		{"one minute behind", device.Add(-time.Minute), false},
		{"equal", device, false},
	}
	for _, c := range cases {
		if got := clockNeedsSet(c.now, device); got != c.want {
			t.Fatalf("%s: clockNeedsSet = %v, want %v", c.name, got, c.want)
		}
	}
	if clockNeedsSet(device.Add(-time.Hour), time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("a device date before 2025 must never be used")
	}
}
