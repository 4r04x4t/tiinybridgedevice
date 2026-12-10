package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// useFakeMeminfo points the memory figures at a fake /proc/meminfo.
func useFakeMeminfo(t *testing.T, contents string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := procMeminfoPath
	procMeminfoPath = path
	t.Cleanup(func() { procMeminfoPath = previous })
}

// The live router: MemFree is small because the kernel keeps free RAM as
// page cache, while MemAvailable says 7.6 MB can still be had.
const routerMeminfo = `MemTotal:          25536 kB
MemFree:            1768 kB
MemAvailable:       7600 kB
Buffers:             512 kB
Cached:             6200 kB
SwapCached:            0 kB
`

func memoryProbe(t *testing.T) componentDefinition {
	t.Helper()
	registry := newHealthRegistry(newRouteTestBridge(t, Config{}))
	for _, component := range registry.definitions() {
		if component.name == "memory" {
			return component
		}
	}
	t.Fatal("no memory component")
	return componentDefinition{}
}

func TestAvailableRAMUsesMemAvailable(t *testing.T) {
	useFakeMeminfo(t, routerMeminfo)
	if got := readFreeRAMKB(); got != 7600 {
		t.Fatalf("available RAM = %d kB, want MemAvailable 7600", got)
	}
}

func TestAvailableRAMFallsBackToFreePlusCache(t *testing.T) {
	useFakeMeminfo(t, "MemTotal: 25536 kB\nMemFree: 1768 kB\nBuffers: 512 kB\nCached: 6200 kB\n")
	if got := readFreeRAMKB(); got != 1768+512+6200 {
		t.Fatalf("available RAM = %d kB, want MemFree+Buffers+Cached = %d", got, 1768+512+6200)
	}
}

func TestMemoryProbeIsHealthyWhenOnlyMemFreeIsLow(t *testing.T) {
	useFakeMeminfo(t, routerMeminfo)
	ok, detail, err := memoryProbe(t).probe(context.Background())
	if err != nil || !ok {
		t.Fatalf("memory probe unhealthy with 7.6 MB available: ok=%v detail=%q err=%v", ok, detail, err)
	}
}

func TestMemoryProbeIsUnhealthyWhenLittleIsAvailable(t *testing.T) {
	useFakeMeminfo(t, "MemTotal: 25536 kB\nMemFree: 900 kB\nMemAvailable: 2500 kB\n")
	ok, detail, _ := memoryProbe(t).probe(context.Background())
	if ok {
		t.Fatalf("memory probe healthy with 2.5 MB available (detail %q), want unhealthy below %d kB", detail, memoryLowWaterKB)
	}
}
