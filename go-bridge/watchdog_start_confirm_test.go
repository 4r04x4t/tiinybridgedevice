package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	loadingNothing = `{"object":"list","running":["chat-model"],"pending":[],"instances":{"running":[],"pending":[]}}`
	loadingPending = `{"running":["chat-model"],"pending":["owner/big-model"],"instances":{"running":[],"pending":[{"model_id":"owner/big-model","status":"loading"}]}}`
	loadingDone    = `{"running":["chat-model","owner/big-model"],"pending":[]}`
)

// loadingDevice accepts every start of owner/big-model and answers
// /api/v1/models/running with the text the test sets. chat-model always runs.
type loadingDevice struct {
	running atomic.Value // string
	polls   atomic.Int64
	starts  atomic.Int64
}

func (d *loadingDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/v1/models/running":
		d.polls.Add(1)
		_, _ = w.Write([]byte(d.running.Load().(string)))
	case r.URL.Path == "/api/v1/models":
		_, _ = w.Write([]byte(`{"data":[{"fullname":"chat-model"},{"fullname":"owner/big-model"}]}`))
	case strings.HasSuffix(r.URL.Path, "/start"):
		d.starts.Add(1)
		_, _ = w.Write([]byte(`{}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func newLoadingBridge(t *testing.T) (*Bridge, *loadingDevice) {
	t.Helper()
	device := &loadingDevice{}
	device.running.Store(loadingNothing)
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	return newRouteTestBridge(t, Config{
		DeviceIP:    strings.TrimPrefix(server.URL, "http://"),
		PinnedModel: "owner/big-model",
	}), device
}

func pinState(b *Bridge) (pinRetryState, WatchdogStats) {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.state.pinRetry, b.state.watchdog
}

// The check used to poll the device for up to 90 s while it held modelMu: a
// chat with a model that was already running waited behind it, and so did the
// failover probe in the same loop.
func TestPinCheckDoesNotWaitForASlowModelStart(t *testing.T) {
	bridge, device := newLoadingBridge(t)
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		bridge.checkAndPinModel(context.Background())
		_ = bridge.ensureModelRunning(context.Background(), "chat-model")
	}()
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("a request for a running model still waits for the pinned model to load")
	}
	if starts, polls := device.starts.Load(), device.polls.Load(); starts != 1 || polls > 3 {
		t.Fatalf("starts = %d, /running calls = %d; want 1 start and at most 3 calls", starts, polls)
	}
	if _, stats := pinState(bridge); stats.IsLoaded || stats.Recoveries != 0 || stats.LastError != pinLoadingStatus {
		t.Fatalf("status while the model loads = %+v", stats)
	}
}

func TestPinStartIsConfirmedByALaterCheck(t *testing.T) {
	bridge, device := newLoadingBridge(t)
	bridge.checkAndPinModel(context.Background())
	device.running.Store(loadingPending)
	bridge.checkAndPinModel(context.Background())
	device.running.Store(loadingDone)
	bridge.checkAndPinModel(context.Background())

	retry, stats := pinState(bridge)
	if !stats.IsLoaded || stats.Recoveries != 1 || stats.LastError != "" || retry.startID != "" {
		t.Fatalf("after the model came up: stats = %+v, retry = %+v", stats, retry)
	}
	if starts := device.starts.Load(); starts != 1 {
		t.Fatalf("a loading model was started %d times, want 1", starts)
	}
}

func TestPinStartThatDropsOrTimesOutIsAFailedStart(t *testing.T) {
	cases := []struct {
		name  string
		after func(*Bridge, *loadingDevice)
	}{
		{"load dropped after pending", func(b *Bridge, d *loadingDevice) {
			d.running.Store(loadingPending)
			b.checkAndPinModel(context.Background())
			d.running.Store(loadingNothing)
		}},
		{"not up in time", func(b *Bridge, _ *loadingDevice) {
			b.state.mu.Lock()
			b.state.pinRetry.verifyUntil = time.Now().Add(-time.Second)
			b.state.mu.Unlock()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, device := newLoadingBridge(t)
			bridge.checkAndPinModel(context.Background())
			tc.after(bridge, device)
			bridge.checkAndPinModel(context.Background())

			retry, stats := pinState(bridge)
			if stats.IsLoaded || !strings.Contains(stats.LastError, "did not stay loaded") {
				t.Fatalf("watchdog status = %+v", stats)
			}
			if retry.failures != 1 || retry.startID != "" || !retry.nextAttempt.After(time.Now()) {
				t.Fatalf("retry state = %+v, want one failure with a back-off", retry)
			}
			if starts := device.starts.Load(); starts != 1 {
				t.Fatalf("starts = %d, want no second start inside the back-off", starts)
			}
		})
	}
}

func TestClearingThePinForgetsAnUnconfirmedStart(t *testing.T) {
	bridge, _ := newLoadingBridge(t)
	bridge.checkAndPinModel(context.Background())
	bridge.SetPinnedModel("")
	if retry, stats := pinState(bridge); retry.startID != "" || stats.LastError != "" {
		t.Fatalf("after the pin was cleared: stats = %+v, retry = %+v", stats, retry)
	}
}
