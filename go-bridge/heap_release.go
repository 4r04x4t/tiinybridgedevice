package main

import (
	"context"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

// With GOGC=400 the Go runtime collects for the first time when the heap nears
// the memory limit, and its two-minute periodic collection only starts after
// that first one. On the router (24.9 MB of RAM) an idle bridge therefore kept
// about 300 kB more garbage every minute, and a few large chats kept 9 to
// 12 MB, until the kernel evicted the bridge's own code pages and spent all its
// time reading them back from flash (docs/tasks/BUDGET.md).
//
// Memory is handed back at two points: when a request that left a lot behind
// gives up the inference slot, so that the next one does not add to it, and on
// a timer for everything that never takes the slot. Both wait for a minimum
// amount: frequent collections touch code all over the binary and slowed the
// router down as well.
const (
	heapReleaseEvery    = 15 * time.Second
	heapReleaseStep     = 1 << 20 // growth since the last collection, for the timer
	heapReleaseRetained = 4 << 20 // memory held from the system, after a request
)

// heapUse is what the runtime says about the heap.
type heapUse struct {
	allocated uint64 // live objects and garbage not collected yet
	retained  uint64 // memory held from the system, used or not
}

// heapReleaser decides when to collect. The functions are fields so that tests
// can count collections without a real heap. A nil releaser does nothing.
type heapReleaser struct {
	mu        sync.Mutex
	afterLast uint64 // allocated right after the last collection
	read      func() heapUse
	release   func()
}

// newHeapReleaser returns nil when no memory limit is set: a PC has RAM to
// spare and keeps the runtime's own pacing.
func newHeapReleaser() *heapReleaser {
	if !memoryIsLimited() {
		return nil
	}
	return &heapReleaser{read: readHeapUse, release: debug.FreeOSMemory}
}

// memoryIsLimited reports whether GOMEMLIMIT is set, as in the router's init
// script.
func memoryIsLimited() bool {
	return debug.SetMemoryLimit(-1) != math.MaxInt64
}

func readHeapUse() heapUse {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return heapUse{allocated: stats.HeapAlloc, retained: stats.HeapSys - stats.HeapReleased}
}

// tick collects when the heap grew by heapReleaseStep since the last
// collection. It reports whether it did.
func (h *heapReleaser) tick() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.read().allocated
	if now < h.afterLast {
		h.afterLast = now // the runtime collected on its own
	}
	if now-h.afterLast < heapReleaseStep {
		return false
	}
	h.collectLocked()
	return true
}

// afterRequest collects when a request left much memory behind. Small requests
// stay below the limit and do not pay for a collection.
func (h *heapReleaser) afterRequest() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.read().retained >= heapReleaseRetained {
		h.collectLocked()
	}
}

func (h *heapReleaser) collectLocked() {
	h.release()
	h.afterLast = h.read().allocated
}

// startHeapRelease runs apart from the monitor loop, which can wait minutes
// for a stalled device while requests keep filling the heap.
func (b *Bridge) startHeapRelease(ctx context.Context) {
	if b.heap == nil {
		return
	}
	b.goSafe("heap-release", func() {
		ticker := time.NewTicker(heapReleaseEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				b.heap.tick()
			}
		}
	}, GoSafeOptions{Restart: true})
}
