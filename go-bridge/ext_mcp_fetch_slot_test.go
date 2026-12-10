package main

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Fetches of different servers do not overlap: at most one tools/list reply
// is read and parsed at a time, which bounds the memory a fetch takes.
func TestExtMCPFetchesOneToolListAtATime(t *testing.T) {
	var inFlight, peak atomic.Int32
	fake := newExtFake()
	fake.handle("tools/list", func(w http.ResponseWriter, req extFakeRequest) {
		now := inFlight.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		inFlight.Add(-1)
		fake.defaultHandler(w, req)
	})
	reg, _ := newTestExtRegistry(t, extMCPLAN, fake)
	names := []string{"aa", "bb", "cc"}
	for _, name := range names {
		if err := reg.store.put(extTestEntry(name)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(names))
	for _, name := range names {
		entry, _ := reg.store.get(name)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- reg.fetch(context.Background(), entry)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := peak.Load(); got != 1 {
		t.Fatalf("%d tool lists were fetched at once, want 1", got)
	}
}
