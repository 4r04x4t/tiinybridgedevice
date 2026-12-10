package main

import (
	"context"
	"fmt"
	"testing"
)

// The threshold itself: MemFree stays above the old 2048 kB limit in every
// case, so only the 3072 kB MemAvailable low-water mark decides.
func TestMemoryProbeLowWaterMarkIs3072KB(t *testing.T) {
	cases := []struct {
		availableKB int
		healthy     bool
	}{
		{2500, false},
		{3071, false},
		{3072, true},
		{4096, true},
	}
	for _, tc := range cases {
		useFakeMeminfo(t, fmt.Sprintf("MemTotal: 25536 kB\nMemFree: 2600 kB\nMemAvailable: %d kB\n", tc.availableKB))
		ok, detail, err := memoryProbe(t).probe(context.Background())
		if err != nil || ok != tc.healthy {
			t.Fatalf("MemAvailable %d kB: healthy=%v (detail %q, err %v), want %v", tc.availableKB, ok, detail, err, tc.healthy)
		}
	}
}
