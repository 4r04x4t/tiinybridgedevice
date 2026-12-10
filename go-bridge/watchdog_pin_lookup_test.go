package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newPinLookupBridge(t *testing.T, device *aliasModelDevice, pinned string) *Bridge {
	t.Helper()
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	previousPause, previousPoll := modelSwapPause, modelPollInterval
	modelSwapPause, modelPollInterval = time.Millisecond, time.Millisecond
	t.Cleanup(func() { modelSwapPause, modelPollInterval = previousPause, previousPoll })
	return newRouteTestBridge(t, Config{
		DeviceIP:       strings.TrimPrefix(server.URL, "http://"),
		OpenAIUpstream: server.URL + "/v1",
		PinnedModel:    pinned,
		PinForceReload: true,
	})
}

// A pinned alias such as "default" starts the model it stands for, and once
// that model runs the watchdog counts the pin as loaded.
func TestPinWatchdogStartsTheModelAPinnedAliasStandsFor(t *testing.T) {
	device := newAliasDevice()
	bridge := newPinLookupBridge(t, device, "default")

	bridge.checkAndPinModel(context.Background())
	want := "POST /api/v1/models/" + aliasTestModel + "/start"
	if starts := device.startCalls(); len(starts) != 1 || starts[0] != want {
		t.Fatalf("start calls = %v, want only %q", starts, want)
	}

	expirePinBackoff(bridge)
	bridge.checkAndPinModel(context.Background())
	if starts := device.startCalls(); len(starts) != 1 {
		t.Fatalf("the running alias target was started again: %v", starts)
	}
	bridge.state.mu.RLock()
	stats := bridge.state.watchdog
	bridge.state.mu.RUnlock()
	if !stats.IsLoaded || stats.LastError != "" {
		t.Fatalf("watchdog stats with the alias target running = %+v", stats)
	}
	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("unload_all calls = %d, want 0", n)
	}
}

// A pinned name the device does not know never unloads the running models,
// even with forced reloads on, and the watchdog says why.
func TestPinWatchdogNeverUnloadsForAnUnknownPinnedModel(t *testing.T) {
	device := newAliasDevice()
	bridge := newPinLookupBridge(t, device, "no-such-model")

	for cycle := 0; cycle < 6; cycle++ {
		expirePinBackoff(bridge)
		bridge.checkAndPinModel(context.Background())
	}
	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("unload_all calls = %d for a model the device does not know, want 0", n)
	}
	if starts := device.startCalls(); len(starts) != 0 {
		t.Fatalf("start calls = %v, want none for a model the device does not know", starts)
	}
	bridge.state.mu.RLock()
	stats := bridge.state.watchdog
	bridge.state.mu.RUnlock()
	if stats.IsLoaded || !strings.Contains(stats.LastError, "not installed") {
		t.Fatalf("watchdog stats = %+v, want a 'not installed' error", stats)
	}
}

// A start the device refuses by name (404) is not something unload_all can
// fix, so forced reloads never send it.
func TestPinWatchdogDoesNotForceUnloadWhenTheStartIsRefused(t *testing.T) {
	device := newAliasDevice()
	device.nativeList = `{"data":[{"fullname":"listed-but-broken"},{"fullname":"other-model"}]}`
	bridge := newPinLookupBridge(t, device, "listed-but-broken")

	for cycle := 0; cycle < 6; cycle++ {
		expirePinBackoff(bridge)
		bridge.checkAndPinModel(context.Background())
	}
	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("unload_all calls = %d after starts refused with 404, want 0", n)
	}
}
