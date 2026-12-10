package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMCPHealthReportsRecordedStateWithoutProbing(t *testing.T) {
	var hits atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
		DeviceIP:     strings.TrimPrefix(device.URL, "http://"),
	})
	bridge.state.mu.Lock()
	bridge.state.usbReachable, bridge.state.usbFailStreak = false, 2
	bridge.state.mu.Unlock()
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tiiny_health","arguments":{}}}`

	for i := 0; i < 3; i++ {
		rec := authTestRequest(bridge, http.MethodPost, "/mcp", call, "client-token", lanTestRemoteAddr)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "usb_reachable") {
			t.Fatalf("tiiny_health = %d %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `\"usb_reachable\": false`) {
			t.Fatalf("tiiny_health does not report the recorded state: %s", rec.Body.String())
		}
	}

	if got := hits.Load(); got != 0 {
		t.Fatalf("a client token made the bridge send %d device requests through tiiny_health", got)
	}
	bridge.state.mu.RLock()
	defer bridge.state.mu.RUnlock()
	if bridge.state.usbReachable || bridge.state.usbFailStreak != 2 {
		t.Fatalf("tiiny_health changed the failover state: reachable=%v fail streak=%d",
			bridge.state.usbReachable, bridge.state.usbFailStreak)
	}
}

func TestMCPHealthStillProbesForTheLocalStdioUser(t *testing.T) {
	var hits atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(device.URL, "http://")})

	// No monitor loop runs in the stdio process, so nothing else records the state.
	result := bridge.executeMCPHealth(withLocalStdioCaller(context.Background()), nil)

	text, _ := json.Marshal(result)
	if hits.Load() == 0 || !strings.Contains(string(text), `\"usb_reachable\": true`) {
		t.Fatalf("stdio tiiny_health: device requests=%d result=%s", hits.Load(), text)
	}
}
