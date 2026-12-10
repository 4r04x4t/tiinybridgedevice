package main

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// A server that is down when the bridge starts gets its tools listed once it
// comes up, without any call: the background warm-up runs again after the
// backoff, one fetch at a time.
func TestExtMCPRewarmsAServerThatWasDownAtStart(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	fake := newExtFake()
	fake.handle("initialize", func(w http.ResponseWriter, req extFakeRequest) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fake.defaultHandler(w, req)
	})
	previous := extRewarmInterval
	extRewarmInterval = 20 * time.Millisecond
	t.Cleanup(func() { extRewarmInterval = previous })
	reg, clock := newTestExtRegistry(t, extMCPLAN, fake)
	entry := extTestEntry("srv")
	entry.Pins = []extPinInput{{Name: "echo", SHA256: extToolHash("echo", "Echo text", map[string]any{"type": "object"})}}
	if err := reg.store.put(entry); err != nil {
		t.Fatal(err)
	}
	reg.startWarmUp()
	reg.startRewarm()
	t.Cleanup(reg.close)
	reg.warm.Wait()
	if defs := reg.ToolDefs(); len(defs) != 0 {
		t.Fatalf("tools of a down server listed: %v", extToolNames(defs))
	}

	down.Store(false)
	time.Sleep(150 * time.Millisecond) // several ticks inside the backoff
	if n := len(fake.seen("initialize")); n != 1 {
		t.Fatalf("initialize sent %d times inside the backoff, want 1", n)
	}
	clock.Add(31 * time.Second)
	waitFor(t, "ext tools listed after the server came up", func() bool {
		return len(reg.ToolDefs()) == 1
	})
	if n := len(fake.seen("initialize")); n != 2 {
		t.Fatalf("initialize sent %d times, want 2", n)
	}
}
