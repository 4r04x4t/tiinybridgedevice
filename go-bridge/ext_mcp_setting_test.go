package main

import (
	"flag"
	"os"
	"strings"
	"testing"
)

// TIINY_EXT_MCP is the default of --ext-mcp, a flag on the command line wins,
// and the default is off.
func TestExtMCPFlagReadsTheEnvironment(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want string
	}{
		{"default", "", nil, "off"},
		{"environment", "lan", nil, "lan"},
		{"flag wins over environment", "lan", []string{"--ext-mcp", "public"}, "public"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TIINY_EXT_MCP", tc.env)
			var cfg Config
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			registerExtMCPFlag(fs, &cfg)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if cfg.ExtMCP != tc.want {
				t.Fatalf("ExtMCP = %q, want %q", cfg.ExtMCP, tc.want)
			}
		})
	}
}

// An invalid mode stops the start instead of silently meaning off.
func TestNewBridgeRefusesAnInvalidExtMCPMode(t *testing.T) {
	if _, err := newBridge(Config{ExtMCP: "sometimes", routeStatePath: t.TempDir() + "/routes.json"}); err == nil || !strings.Contains(err.Error(), "TIINY_EXT_MCP") {
		t.Fatalf("newBridge with ExtMCP=sometimes: err = %v, want the TIINY_EXT_MCP error", err)
	}
	for _, mode := range []string{"", "off", "lan", "public", "all", "1"} {
		if _, err := newBridge(Config{ExtMCP: mode, BridgeToken: "test-admin-token", routeStatePath: t.TempDir() + "/routes.json"}); err != nil {
			t.Fatalf("newBridge with ExtMCP=%q: %v", mode, err)
		}
	}
}

// The systemd unit reads its settings from an environment file, so the
// setting needs no ExecStart flag there; the unit names the key so an owner
// finds it.
func TestServiceUnitNamesTheExtMCPSetting(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.service")
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	if !strings.Contains(unit, "EnvironmentFile=") || !strings.Contains(unit, "TIINY_EXT_MCP") {
		t.Fatal("tiiny-bridge.service does not mention TIINY_EXT_MCP next to its EnvironmentFile")
	}
}
