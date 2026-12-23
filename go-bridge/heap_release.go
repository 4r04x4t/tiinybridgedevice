package main

import (
	"context"
	"math"
	"runtime"
	"runtime/debug"
	"time"
)

// With GOGC=400 the Go runtime collects for the first time when the heap nears
// the memory limit, and its two-minute periodic collection only starts after
// that first one. On the router (24.9 MB of RAM) an idle bridge therefore kept
// about 300 kB more garbage every minute until the kernel evicted the bridge's
// own code pages and spent all its time reading them back from flash.
//
// The release loop hands garbage back while there is little of it. It collects
// only after the heap grew by heapReleaseStep, so an idle bridge collects every
// few minutes: frequent collections touch code all over the binary and slowed
// the router down as well (docs/tasks/BUDGET.md).
const (
	heapReleaseEvery = 15 * time.Second
	heapReleaseStep  = 1 << 20
)

// heapReleaser decides when to collect. The functions are fields so that tests
// can count collections without a real heap.
type heapReleaser struct {
	afterLast uint64 // heap in use right after the last collection
	inUse     func() uint64
	release   func()
}

func newHeapReleaser() *heapReleaser {
	return &heapReleaser{inUse: heapInUse, release: debug.FreeOSMemory}
}

func heapInUse() uint64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// check collects when the heap grew enough and reports whether it did.
func (h *heapReleaser) check() bool {
	now := h.inUse()
	if now < h.afterLast {
		h.afterLast = now // the runtime collected on its own
	}
	if now-h.afterLast < heapReleaseStep {
		return false
	}
	h.release()
	h.afterLast = h.inUse()
	return true
}

// memoryIsLimited reports whether GOMEMLIMIT is set, as in the router's init
// script. A PC has RAM to spare and keeps the runtime's own pacing.
func memoryIsLimited() bool {
	return debug.SetMemoryLimit(-1) != math.MaxInt64
}

// startHeapRelease runs apart from the monitor loop, which can wait minutes
// for a stalled device while requests keep filling the heap.
func (b *Bridge) startHeapRelease(ctx context.Context) {
	if !memoryIsLimited() {
		return
	}
	b.goSafe("heap-release", func() {
		releaser := newHeapReleaser()
		ticker := time.NewTicker(heapReleaseEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				releaser.check()
			}
		}
	}, GoSafeOptions{Restart: true})
}
