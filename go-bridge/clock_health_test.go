package main

import (
	"context"
	"testing"
	"time"
)

// useJumpingHealthClock starts the registry clock before 2025 and returns a
// function that syncs it, as the clock repair does on the router.
func useJumpingHealthClock(t *testing.T) (sync func(), before, after time.Time) {
	t.Helper()
	before = time.Date(2023, 4, 29, 7, 9, 36, 0, time.UTC)
	after = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	current := before
	previous := healthClock
	healthClock = func() time.Time { return current }
	t.Cleanup(func() { healthClock = previous })
	return func() { current = after }, before, after
}

func clockLikeComponent(synced func() bool, sync func()) componentDefinition {
	return componentDefinition{
		name: "clock",
		probe: func(context.Context) (bool, string, error) {
			return synced(), healthClock().UTC().Format(time.RFC3339), nil
		},
		repair: func(context.Context) error {
			sync()
			return nil
		},
	}
}

func TestClockComponentShowsTheSyncedTimeAfterItsRepair(t *testing.T) {
	sync, _, after := useJumpingHealthClock(t)
	isSynced := false
	component := clockLikeComponent(func() bool { return isSynced }, func() { sync(); isSynced = true })
	registry := newHealthRegistry(newRouteTestBridge(t, Config{}))

	registry.checkComponent(context.Background(), component)

	state := registry.Snapshot()[0]
	want := after.Format(time.RFC3339)
	if !state.Healthy || state.Detail != want || state.LastChecked != want {
		t.Fatalf("after a successful clock sync: healthy=%v detail=%q last_checked=%q, want the synced time %q",
			state.Healthy, state.Detail, state.LastChecked, want)
	}
	if state.LastRepair != want {
		t.Fatalf("last_repair = %q, want the time the repair ended %q", state.LastRepair, want)
	}
}

func TestClockComponentIsRecheckedWhenTheClockIsSyncedElsewhere(t *testing.T) {
	sync, before, after := useJumpingHealthClock(t)
	bridge := newRouteTestBridge(t, Config{})
	registry := newHealthRegistry(bridge)
	bridge.healthRegistry = registry

	registry.checkComponent(context.Background(), componentDefinition{
		name:  "clock",
		probe: func(context.Context) (bool, string, error) { return false, before.Format(time.RFC3339), nil },
	})
	sync()
	bridge.noteClockSynced(context.Background())

	for _, state := range registry.Snapshot() {
		if state.Name != "clock" {
			continue
		}
		if want := after.Format(time.RFC3339); state.LastChecked != want || state.Detail != want {
			t.Fatalf("clock component after a sync: detail=%q last_checked=%q, want %q", state.Detail, state.LastChecked, want)
		}
		return
	}
	t.Fatal("no clock component")
}
