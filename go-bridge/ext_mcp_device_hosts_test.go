package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// startExtMCPForTest starts the external MCP gateway of bridge in lan mode
// with an empty registry and restores the globals afterwards.
func startExtMCPForTest(t *testing.T, cfg Config) *Bridge {
	t.Helper()
	useExtMCPStateDir(t)
	useExtMCPProvider(t)
	previous := extDeviceHosts
	t.Cleanup(func() { extDeviceHosts = previous })
	cfg.ExtMCP = "lan"
	cfg.BridgeToken = "test-admin-token"
	bridge := newRouteTestBridge(t, cfg)
	bridge.startExtMCP()
	return bridge
}

// Every address of the Tiiny is refused as a LAN target: the USB address,
// the Wi-Fi address next to it, and the Wi-Fi address of a Wi-Fi-only setup.
func TestExtMCPRefusesEveryTiinyAddress(t *testing.T) {
	cases := []struct {
		name   string
		cfg    Config
		target string
	}{
		{"usb", Config{DeviceIP: "192.168.42.2", WifiIP: "192.168.43.7"}, "192.168.42.2"},
		{"wifi next to usb", Config{DeviceIP: "192.168.42.2", WifiIP: "192.168.43.7"}, "192.168.43.7"},
		{"wifi only", Config{WifiIP: "192.168.43.7"}, "192.168.43.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			startExtMCPForTest(t, tc.cfg)
			in := extServerInput{Name: "pc", URL: "http://" + tc.target + ":9895/mcp", Network: "lan"}
			_, err := extMCP.Upsert(context.Background(), in)
			if !errors.Is(err, errExtMCPInvalid) || !strings.Contains(err.Error(), "Tiiny") {
				t.Fatalf("Upsert %s: err = %v, want the Tiiny device refused", tc.target, err)
			}
		})
	}
}

// The device can move (discovery, failover). The LAN client checks the
// current device addresses again when it dials, so a target saved earlier
// that is now the Tiiny is never reached.
func TestExtMCPLANClientRefusesTheTiinyAtDialTime(t *testing.T) {
	var hits atomic.Int32
	addr := startExtFake(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	previous := extDeviceHosts
	t.Cleanup(func() { extDeviceHosts = previous })
	extDeviceHosts = func() []string { return []string{addr.Addr().String()} }

	client := newLANPinnedHTTPClient(5*time.Second, addr)
	resp, err := client.Post("http://"+addr.String()+"/mcp", "application/json", strings.NewReader(`{}`))
	if err == nil {
		resp.Body.Close()
		t.Fatal("the LAN client reached an address of the Tiiny")
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the device address got %d requests", n)
	}
	extDeviceHosts = func() []string { return nil }
	resp, err = client.Post("http://"+addr.String()+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("a non-device target was refused: %v", err)
	}
	resp.Body.Close()
}
