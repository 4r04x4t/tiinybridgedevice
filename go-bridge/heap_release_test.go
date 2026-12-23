package main

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"
)

// fakeHeap stands in for the Go heap: a release drops it to live.
type fakeHeap struct {
	used, live uint64
	releases   int
}

func (f *fakeHeap) releaser() *heapReleaser {
	return &heapReleaser{
		read:    func() heapUse { return heapUse{allocated: f.used, retained: f.used} },
		release: func() { f.releases++; f.used = f.live },
	}
}

func TestHeapReleaseTimerCollectsOnlyAfterRealGrowth(t *testing.T) {
	heap := &fakeHeap{used: 3 << 20, live: 900 << 10}
	releaser := heap.releaser()
	if !releaser.tick() || heap.releases != 1 {
		t.Fatal("the start-up garbage was not released")
	}
	// An idle bridge makes about 75 kB of garbage per tick.
	for i := 0; i < 13; i++ {
		heap.used += 75 << 10
		if releaser.tick() {
			t.Fatalf("collected after %d kB of growth", (i+1)*75)
		}
	}
	heap.used += 75 << 10
	if !releaser.tick() || heap.releases != 2 {
		t.Fatalf("no collection after 1 MiB of growth (releases = %d)", heap.releases)
	}
}

func TestHeapReleaseFollowsACollectionOfTheRuntime(t *testing.T) {
	heap := &fakeHeap{used: 8 << 20, live: 7 << 20}
	releaser := heap.releaser()
	releaser.tick()
	heap.used = 1 << 20 // the runtime collected a large request by itself
	if releaser.tick() {
		t.Fatal("collected right after the heap shrank")
	}
	heap.used += heapReleaseStep
	if !releaser.tick() {
		t.Fatal("growth is still measured from the old, larger heap")
	}
}

// A coding agent sends large chats back to back. Each must hand its memory back
// before the next one takes the slot; a small chat must not cost a collection.
func TestInferenceSlotReleasesWhatALargeRequestLeft(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	heap := &fakeHeap{used: 1 << 20, live: 1 << 20}
	bridge.heap = heap.releaser()
	request := func(garbage uint64) {
		release, ok := bridge.acquireInferenceSlot(context.Background())
		if !ok {
			t.Fatal("no inference slot")
		}
		heap.used += garbage
		release()
	}
	request(500 << 10)
	if heap.releases != 0 {
		t.Fatal("a small request triggered a collection")
	}
	for i := 1; i <= 3; i++ {
		request(6 << 20)
		if heap.releases != i || heap.used != heap.live {
			t.Fatalf("after large request %d: %d releases, %d bytes in use", i, heap.releases, heap.used)
		}
	}
}

// Counting tokens reads the whole conversation but never takes the slot.
func TestTokenCountReleasesWhatItLeft(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	heap := &fakeHeap{used: 6 << 20, live: 1 << 20}
	bridge.heap = heap.releaser()
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, "/anthropic/v1/messages/count_tokens",
		strings.NewReader(`{"model":"model-a","messages":[{"role":"user","content":"hello"}]}`)))
	if rec.Code != http.StatusOK || heap.releases != 1 {
		t.Fatalf("status %d, %d releases, want 200 and 1: %s", rec.Code, heap.releases, rec.Body.String())
	}
}

func TestHeapReleaseNeedsAMemoryLimit(t *testing.T) {
	previous := debug.SetMemoryLimit(math.MaxInt64)
	t.Cleanup(func() { debug.SetMemoryLimit(previous) })
	if newHeapReleaser() != nil {
		t.Fatal("no limit is set, but memory would be released")
	}
	(*heapReleaser)(nil).afterRequest() // what every request does on a PC
	debug.SetMemoryLimit(14 << 20)
	if newHeapReleaser() == nil {
		t.Fatal("the router's limit is not seen")
	}
}
