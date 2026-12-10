package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The uci staging area is shared by the whole router. While one request
// stages, commits or reverts its changes, no other VPN or Wi-Fi request may
// run a uci command: its revert would wipe, or its commit would commit, the
// first request's half-staged section.
func TestUCIChangesOfConcurrentRequestsDoNotInterleave(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	commands := stubWireGuard(t, func(line string) ([]byte, error) {
		if line == "uci add network wireguard_wg0" {
			return []byte("cfg0a1b2c\n"), nil
		}
		if line == "uci set network.cfg0a1b2c.description=first" {
			once.Do(func() { close(entered) })
			<-release
		}
		return nil, nil
	})
	previousWifi := routerWifiInstalled
	routerWifiInstalled = func() bool { return true }
	t.Cleanup(func() { routerWifiInstalled = previousWifi })
	bridge := newRouteTestBridge(t, Config{})

	peer := func(name string) string {
		return `{"action":"add_peer","peer_name":"` + name + `","client_pubkey":"` + testWGPublicKey + `"}`
	}
	requests := []struct {
		handler    http.HandlerFunc
		path, body string
	}{
		{bridge.handleRouterVPN, "/router/vpn", peer("first")},
		{bridge.handleRouterVPN, "/router/vpn", peer("second")},
		{bridge.handleRouterVPN, "/router/vpn", `{"action":"setup_server"}`},
		{bridge.handleRouterWifi, "/router/wifi", `{"enabled":true}`},
	}
	results := make(chan *httptest.ResponseRecorder, len(requests))
	var running sync.WaitGroup
	start := func(i int) {
		running.Add(1)
		go func() {
			defer running.Done()
			results <- serveHandler(requests[i].handler, http.MethodPost, requests[i].path, requests[i].body)
		}()
	}
	start(0)
	<-entered
	held := len(commands.lines())
	for i := 1; i < len(requests); i++ {
		start(i)
	}
	time.Sleep(300 * time.Millisecond)
	during := commands.lines()[held:]
	close(release)
	running.Wait()
	close(results)

	if len(during) != 0 {
		t.Fatalf("other requests ran uci commands while the first one held the staging area: %s", strings.Join(during, " | "))
	}
	for rec := range results {
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	}
}
