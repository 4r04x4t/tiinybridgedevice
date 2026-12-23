package main

import (
	"math"
	"runtime/debug"
	"testing"
)

// fakeHeap stands in for the Go heap: release drops it to live.
type fakeHeap struct {
	used, live uint64
	releases   int
}

func (f *fakeHeap) releaser() *heapReleaser {
	return &heapReleaser{
		inUse:   func() uint64 { return f.used },
		release: func() { f.releases++; f.used = f.live },
	}
}

func TestHeapReleaseCollectsOnlyAfterRealGrowth(t *testing.T) {
	heap := &fakeHeap{used: 3 << 20, live: 900 << 10}
	releaser := heap.releaser()
	if !releaser.check() || heap.releases != 1 {
		t.Fatal("the start-up garbage was not released")
	}
	// An idle bridge makes about 75 kB of garbage per check.
	for i := 0; i < 13; i++ {
		heap.used += 75 << 10
		if releaser.check() {
			t.Fatalf("collected after %d kB of growth", (i+1)*75)
		}
	}
	heap.used += 75 << 10
	if !releaser.check() || heap.releases != 2 {
		t.Fatalf("no collection after 1 MiB of growth (releases = %d)", heap.releases)
	}
}

func TestHeapReleaseFollowsACollectionOfTheRuntime(t *testing.T) {
	heap := &fakeHeap{used: 8 << 20, live: 7 << 20}
	releaser := heap.releaser()
	releaser.check()
	heap.used = 1 << 20 // the runtime collected a large request by itself
	if releaser.check() {
		t.Fatal("collected right after the heap shrank")
	}
	heap.used += heapReleaseStep
	if !releaser.check() {
		t.Fatal("growth is still measured from the old, larger heap")
	}
}

func TestHeapReleaseRunsOnlyWithAMemoryLimit(t *testing.T) {
	previous := debug.SetMemoryLimit(math.MaxInt64)
	t.Cleanup(func() { debug.SetMemoryLimit(previous) })
	if memoryIsLimited() {
		t.Fatal("no limit is set, but the release loop would run")
	}
	debug.SetMemoryLimit(14 << 20)
	if !memoryIsLimited() {
		t.Fatal("the router's limit is not seen")
	}
}
