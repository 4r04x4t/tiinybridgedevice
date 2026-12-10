package main

import (
	"strings"
	"testing"
)

// Without a bridge token every /mcp caller is an admin, and ext tools are
// admin-only, so the bridge refuses to start with external MCP on.
func TestNewBridgeRefusesExtMCPWithoutABridgeToken(t *testing.T) {
	for _, mode := range []string{"lan", "public", "all", "1"} {
		_, err := newBridge(Config{ExtMCP: mode, routeStatePath: t.TempDir() + "/routes.json"})
		if err == nil || !strings.Contains(err.Error(), "BRIDGE_AUTH_TOKEN") || !strings.Contains(err.Error(), "TIINY_EXT_MCP") {
			t.Fatalf("ExtMCP=%q without a token: err = %v, want a refusal naming both settings", mode, err)
		}
		if _, err := newBridge(Config{ExtMCP: mode, BridgeToken: "test-admin-token", routeStatePath: t.TempDir() + "/routes.json"}); err != nil {
			t.Fatalf("ExtMCP=%q with a token: %v", mode, err)
		}
	}
	for _, mode := range []string{"", "off", "0"} {
		if _, err := newBridge(Config{ExtMCP: mode, routeStatePath: t.TempDir() + "/routes.json"}); err != nil {
			t.Fatalf("ExtMCP=%q without a token: %v", mode, err)
		}
	}
}
