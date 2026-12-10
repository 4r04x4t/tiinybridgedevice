package main

import (
	"os"
	"strings"
	"testing"
)

// The systemd unit must not pin the responses mode: the binary defaults to
// translate and reads TIINY_RESPONSES_MODE (for example from the unit's
// EnvironmentFile), which a fixed flag would override.
func TestSystemdUnitDoesNotHardCodeTheResponsesMode(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.service")
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	if strings.Contains(unit, "--responses-mode") {
		t.Fatal("tiiny-bridge.service hard-codes --responses-mode, so TIINY_RESPONSES_MODE is ignored")
	}
	if !strings.Contains(unit, "ExecStart=/usr/local/bin/tiiny-bridge") || strings.Contains(unit, "\\\n\n") {
		t.Fatalf("ExecStart is missing or a continuation line is left dangling:\n%s", unit)
	}
}
