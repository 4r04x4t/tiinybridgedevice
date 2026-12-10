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

type fakeModelDevice struct {
	mu        sync.Mutex
	calls     []string
	installed string
	running   string
	startFail int // number of start calls that fail before one succeeds
}

func (f *fakeModelDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v1/models/running":
		_, _ = w.Write([]byte(`{"data":[` + f.running + `]}`))
	case r.URL.Path == "/api/v1/models":
		_, _ = w.Write([]byte(`{"data":[` + f.installed + `]}`))
	case r.URL.Path == "/api/v1/models/unload_all":
		f.running = ""
		_, _ = w.Write([]byte(`{}`))
	case strings.HasSuffix(r.URL.Path, "/start"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/models/"), "/start")
		if !strings.Contains(strings.ReplaceAll(f.installed, `\/`, "/"), `"`+id+`"`) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.startFail > 0 {
			f.startFail--
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.running = `{"id":"` + id + `","status":"running"}`
		_, _ = w.Write([]byte(`{}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *fakeModelDevice) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func newModelAutostartBridge(t *testing.T, device *fakeModelDevice) *Bridge {
	t.Helper()
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	previousPause, previousPoll := modelSwapPause, modelPollInterval
	modelSwapPause, modelPollInterval = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { modelSwapPause, modelPollInterval = previousPause, previousPoll })
	return newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://")})
}

func TestUnknownModelDoesNotUnloadTheRunningOnes(t *testing.T) {
	device := &fakeModelDevice{
		installed: `{"id":"big-model"}`,
		running:   `{"id":"big-model","status":"running"}`,
	}
	bridge := newModelAutostartBridge(t, device)

	started := time.Now()
	bridge.ensureModelRunning(context.Background(), "big-modle-typo")

	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("a request for a model that is not installed unloaded every running model (%d unload_all calls)", n)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("waited %s for a model that cannot start", elapsed)
	}
}

func TestInstalledModelStillSwapsIn(t *testing.T) {
	device := &fakeModelDevice{
		installed: `{"id":"big-model"},{"id":"other-model"}`,
		running:   `{"id":"big-model","status":"running"}`,
		startFail: 1,
	}
	bridge := newModelAutostartBridge(t, device)

	bridge.ensureModelRunning(context.Background(), "other-model")

	if n := device.count("POST /api/v1/models/unload_all"); n != 1 {
		t.Fatalf("unload_all calls = %d, want 1 for an installed model that needs the NPU", n)
	}
	if n := device.count("POST /api/v1/models/other-model/start"); n != 2 {
		t.Fatalf("start calls = %d, want 2", n)
	}
}

func TestModelNamesThatChangeTheDevicePathAreNotStarted(t *testing.T) {
	device := &fakeModelDevice{installed: `{"id":"big-model"}`}
	bridge := newModelAutostartBridge(t, device)

	for _, name := range []string{"../webapp", "a/../../sys/reboot", "model?x=1", "model#frag", "model%2f..", "two words"} {
		bridge.ensureModelRunning(context.Background(), name)
	}
	device.mu.Lock()
	calls := len(device.calls)
	device.mu.Unlock()
	if calls != 0 {
		t.Fatalf("the device was called %d times for unsafe model names: %v", calls, device.calls)
	}
}

func TestInstalledModelIsFoundWithEscapedSlashes(t *testing.T) {
	device := &fakeModelDevice{installed: `{"id":"Qwen\/Qwen3-Coder"}`, startFail: 1}
	bridge := newModelAutostartBridge(t, device)

	bridge.ensureModelRunning(context.Background(), "Qwen/Qwen3-Coder")

	if n := device.count("POST /api/v1/models/unload_all"); n != 1 {
		t.Fatalf("an installed model listed with escaped slashes was treated as unknown (unload_all calls = %d)", n)
	}
}
