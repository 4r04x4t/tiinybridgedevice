package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A flood of discovery packets must not start one goroutine (and one UDP
// socket) each: only a few are relayed at a time, the rest are dropped.
func TestUDPDiscoveryRelayIsBounded(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	slots := newUDPRelaySlots()
	release := make(chan struct{})
	var running, peak, finished atomic.Int32
	var done sync.WaitGroup
	relay := func() {
		defer done.Done()
		if now := running.Add(1); now > peak.Load() {
			peak.Store(now)
		}
		<-release
		running.Add(-1)
		finished.Add(1)
	}

	accepted := 0
	for packet := 0; packet < 200; packet++ {
		done.Add(1)
		if bridge.relayUDPDiscoveryInBackground(slots, relay) {
			accepted++
		} else {
			done.Done()
		}
	}
	if accepted != tiinyOSUDPRelayLimit {
		close(release)
		t.Fatalf("%d of 200 packets were relayed at once, want the cap of %d", accepted, tiinyOSUDPRelayLimit)
	}
	close(release)
	done.Wait()
	if peak.Load() > tiinyOSUDPRelayLimit || int(finished.Load()) != accepted {
		t.Fatalf("peak concurrency %d, finished %d of %d", peak.Load(), finished.Load(), accepted)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	done.Add(1)
	if !bridge.relayUDPDiscoveryInBackground(slots, func() { done.Done() }) {
		t.Fatal("no slot was freed after the relays finished")
	}
	done.Wait()
}
