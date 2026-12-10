package main

import (
	"context"
	"testing"
	"time"
)

// In the native list the startable name is fullname (then name), not an "id"
// field: an alias found there starts the fullname.
func TestAutoloadAliasInTheNativeListStartsTheFullname(t *testing.T) {
	device := newAliasDevice()
	device.nativeList = `{"data":[{"id":"internal-7","fullname":"` + aliasTestModel + `","aliases":["default"]},` +
		`{"id":"internal-8","fullname":"other-model"}]}`
	bridge := newAliasAutoloadBridge(t, device)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := bridge.ensureModelRunning(ctx, "default"); err != nil {
		t.Fatalf("ensureModelRunning: %v", err)
	}
	want := "POST /api/v1/models/" + aliasTestModel + "/start"
	if starts := device.startCalls(); len(starts) != 1 || starts[0] != want {
		t.Fatalf("start calls = %v, want only %q", starts, want)
	}
}
