package main

import (
	"os"
	"strings"
	"testing"
)

// The router has about 7.9 MB available to the bridge and no swap. A Go soft
// memory limit above that never makes the GC push back before the kernel's
// OOM killer acts; see docs/tasks/BUDGET.md for the measured numbers.
func TestShippedInitScriptKeepsTheGoMemoryLimitBelowFreeRAM(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `procd_append_param env "GOMEMLIMIT=14MiB" "GOGC=400"`) {
		t.Fatal(`init script does not set GOMEMLIMIT=14MiB with GOGC=400`)
	}
}
