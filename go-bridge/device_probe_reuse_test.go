package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// The probes run every 30 s for as long as the bridge runs. A reply that is
// closed unread makes net/http drop the connection, so each probe paid for a
// new one, which on the router also means code pages read from flash again.
func TestDeviceProbesReuseTheirConnection(t *testing.T) {
	var connections atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"object":"list","data":[` + strings.Repeat(`{"id":"model"},`, 400) + `{"id":"last"}]}`))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://")})
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if !bridge.probeDeviceURL(context.Background(), base) || !bridge.probeOpenWebUI(context.Background(), base) {
			t.Fatal("probe of a healthy device failed")
		}
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("10 probes opened %d connections, want 1", got)
	}
}
