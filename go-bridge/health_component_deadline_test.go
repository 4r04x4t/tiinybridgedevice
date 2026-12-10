package main

import (
	"context"
	"testing"
	"time"
)

// stuckComponent stands for a probe and a repair that wait on a device that
// never answers. Without a deadline they give up only after two seconds.
func stuckComponent(repairHadDeadline *bool) componentDefinition {
	wait := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
			return nil
		}
	}
	return componentDefinition{
		name: "stuck",
		probe: func(ctx context.Context) (bool, string, error) {
			return false, "stuck", wait(ctx)
		},
		repair: func(ctx context.Context) error {
			_, *repairHadDeadline = ctx.Deadline()
			return wait(ctx)
		},
	}
}

// One slow component must not hold up the components checked after it (the
// clock among them) for longer than its own deadline.
func TestHealthComponentCheckIsBoundedByItsOwnDeadline(t *testing.T) {
	previous := healthComponentTimeout
	healthComponentTimeout = 50 * time.Millisecond
	t.Cleanup(func() { healthComponentTimeout = previous })
	registry := newHealthRegistry(newRouteTestBridge(t, Config{}))
	repairHadDeadline := false

	started := time.Now()
	registry.checkComponent(context.Background(), stuckComponent(&repairHadDeadline))

	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("a stuck component held the health check for %s", elapsed)
	}
	if !repairHadDeadline {
		t.Fatal("the repair ran without a deadline")
	}
}

// Under a short deadline (a health repair) the pinned-model start never sends
// unload_all: the deadline could cut the swap between the unload and the new
// start and leave no model running. The monitor loop, with no deadline, still
// forces.
func TestPinnedModelRepairUnderADeadlineDoesNotForceUnload(t *testing.T) {
	bridge, device := newPinBridge(t, true)
	for cycle := 0; cycle < 4; cycle++ {
		expirePinBackoff(bridge)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		bridge.checkAndPinModel(ctx)
		cancel()
	}
	if _, _, unloads := device.counts(); unloads != 0 {
		t.Fatalf("unload_all calls under a short deadline = %d, want 0", unloads)
	}
	expirePinBackoff(bridge)
	bridge.checkAndPinModel(context.Background())
	if _, _, unloads := device.counts(); unloads != 1 {
		t.Fatalf("unload_all calls without a deadline = %d, want 1", unloads)
	}
}
