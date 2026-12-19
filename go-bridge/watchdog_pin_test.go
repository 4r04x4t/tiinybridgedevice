package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// pinDevice is a fake Tiiny that never has the pinned model running and
// counts what the watchdog asks of it.
type pinDevice struct {
	mu        sync.Mutex
	startOK   bool
	started   bool
	running   int
	starts    int
	unloadAll int
}

func (d *pinDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.URL.Path == "/api/v1/models/running":
		d.running++
		if d.started {
			_, _ = w.Write([]byte(`{"data":[{"id":"pinned-model","status":"running"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	case strings.HasSuffix(r.URL.Path, "/start"):
		d.starts++
		if !d.startOK {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		d.started = true
		_, _ = w.Write([]byte(`{}`))
	case r.URL.Path == "/api/v1/models/unload_all":
		d.unloadAll++
		_, _ = w.Write([]byte(`{}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func (d *pinDevice) counts() (running, starts, unloadAll int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running, d.starts, d.unloadAll
}

func newPinBridge(t *testing.T, forceReload bool) (*Bridge, *pinDevice) {
	t.Helper()
	previousPause, previousPoll := modelSwapPause, modelPollInterval
	modelSwapPause, modelPollInterval = time.Millisecond, time.Millisecond
	t.Cleanup(func() { modelSwapPause, modelPollInterval = previousPause, previousPoll })
	device := &pinDevice{}
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:       strings.TrimPrefix(server.URL, "http://"),
		PinnedModel:    "pinned-model",
		PinForceReload: forceReload,
	})
	return bridge, device
}

// expirePinBackoff stands in for the back-off time passing.
func expirePinBackoff(bridge *Bridge) {
	bridge.state.mu.Lock()
	bridge.state.pinRetry.nextAttempt = time.Time{}
	bridge.state.mu.Unlock()
}

func TestPinWatchdogBacksOffAfterAFailedStart(t *testing.T) {
	bridge, device := newPinBridge(t, false)
	for tick := 0; tick < 5; tick++ {
		bridge.checkAndPinModel(context.Background())
	}
	if _, starts, _ := device.counts(); starts != 1 {
		t.Fatalf("start attempts within the back-off window = %d, want 1", starts)
	}
	expirePinBackoff(bridge)
	bridge.checkAndPinModel(context.Background())
	if _, starts, _ := device.counts(); starts != 2 {
		t.Fatalf("start attempts after the back-off window = %d, want 2", starts)
	}
	bridge.state.mu.RLock()
	wait := time.Until(bridge.state.pinRetry.nextAttempt)
	bridge.state.mu.RUnlock()
	if wait <= pinRetryBase {
		t.Fatalf("second failure waits %v, want longer than the first delay %v", wait, pinRetryBase)
	}
}

func TestPinRetryDelayDoublesUpToACap(t *testing.T) {
	if pinRetryDelay(1) != pinRetryBase || pinRetryDelay(2) != 2*pinRetryBase || pinRetryDelay(3) != 4*pinRetryBase {
		t.Fatalf("delays = %v %v %v", pinRetryDelay(1), pinRetryDelay(2), pinRetryDelay(3))
	}
	for _, failures := range []int{10, 40, 100, 1 << 30} {
		if got := pinRetryDelay(failures); got != pinRetryMax {
			t.Fatalf("delay after %d failures = %v, want the cap %v", failures, got, pinRetryMax)
		}
	}
}

func TestPinWatchdogForcesUnloadOnlyAfterRepeatedFailuresAndNotForever(t *testing.T) {
	bridge, device := newPinBridge(t, true)
	wantUnloads := []int{0, 0, 1, 2, 3, 3, 3, 3}
	for cycle, want := range wantUnloads {
		expirePinBackoff(bridge)
		bridge.checkAndPinModel(context.Background())
		if _, _, unloads := device.counts(); unloads != want {
			t.Fatalf("after %d failed cycles unload_all was called %d times, want %d", cycle+1, unloads, want)
		}
	}
}

func TestPinWatchdogLeavesABusyDeviceAlone(t *testing.T) {
	bridge, device := newPinBridge(t, true)
	bridge.state.mu.Lock()
	bridge.state.npuBusy = true
	bridge.state.mu.Unlock()
	bridge.checkAndPinModel(context.Background())
	if running, starts, unloads := device.counts(); running+starts+unloads != 0 {
		t.Fatalf("watchdog touched the device while a request was being served: %d %d %d", running, starts, unloads)
	}

	bridge.state.mu.Lock()
	bridge.state.npuBusy = false
	bridge.state.mu.Unlock()
	bridge.state.modelMu.Lock()
	bridge.checkAndPinModel(context.Background())
	bridge.state.modelMu.Unlock()
	if running, starts, unloads := device.counts(); running+starts+unloads != 0 {
		t.Fatalf("watchdog touched the device during a model swap: %d %d %d", running, starts, unloads)
	}
}

func TestPinWatchdogSuccessResetsTheBackOff(t *testing.T) {
	bridge, device := newPinBridge(t, true)
	bridge.checkAndPinModel(context.Background())
	device.mu.Lock()
	device.startOK = true
	device.mu.Unlock()
	expirePinBackoff(bridge)
	bridge.checkAndPinModel(context.Background())

	bridge.state.mu.RLock()
	retry, stats := bridge.state.pinRetry, bridge.state.watchdog
	bridge.state.mu.RUnlock()
	if retry.failures != 0 || retry.forcedReloads != 0 || !retry.nextAttempt.IsZero() {
		t.Fatalf("retry state after a recovery = %+v", retry)
	}
	if !stats.IsLoaded || stats.Recoveries != 1 || stats.LastError != "" {
		t.Fatalf("watchdog stats after a recovery = %+v", stats)
	}
}
