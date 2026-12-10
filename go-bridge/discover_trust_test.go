package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDiscoveryCandidatesMarkOnlyConfiguredAndUSBPeersTrusted(t *testing.T) {
	candidates := buildDiscoveryCandidates("10.0.0.2", "192.168.1.40",
		[]candidateIP{{ip: "172.16.5.2", transport: "usb"}},
		[]candidateIP{{ip: "192.168.1.66", transport: "lan"}, {ip: "10.0.0.2", transport: "lan"}})
	got := map[string]candidateIP{}
	for _, c := range candidates {
		if _, dup := got[c.ip]; dup {
			t.Fatalf("duplicate candidate %s", c.ip)
		}
		got[c.ip] = c
	}
	want := map[string]bool{
		"10.0.0.2":      true,  // configured device address
		"172.16.5.2":    true,  // peer of a directly connected USB /30 link
		"172.27.3.45":   false, // well-known default, not confirmed by a local USB link
		"172.29.41.121": false,
		"192.168.1.40":  false, // Wi-Fi address is never auto-selected as the USB device
		"192.168.1.66":  false, // answered the UDP broadcast: anyone on the LAN can do that
	}
	for ip, trusted := range want {
		c, ok := got[ip]
		if !ok {
			t.Errorf("candidate %s missing", ip)
			continue
		}
		if c.trusted != trusted {
			t.Errorf("candidate %s trusted = %v, want %v", ip, c.trusted, trusted)
		}
	}
	if got["10.0.0.2"].transport != "usb" {
		t.Errorf("a UDP reply changed the transport of the configured device to %q", got["10.0.0.2"].transport)
	}
}

func TestAutoSelectNeverPicksAnUntrustedDevice(t *testing.T) {
	cases := []struct {
		name    string
		devices []DiscoveredDevice
		wantIP  string
	}{
		{"lan responder only", []DiscoveredDevice{{IP: "192.168.1.66", Transport: "lan", Reachable: true}}, ""},
		{"untrusted usb default", []DiscoveredDevice{{IP: "172.27.3.45", Transport: "usb", Reachable: true}}, ""},
		{"trusted but unreachable", []DiscoveredDevice{{IP: "172.16.5.2", Transport: "usb", Trusted: true}}, ""},
		{"wifi is not the usb device", []DiscoveredDevice{{IP: "192.168.1.40", Transport: "wifi", Reachable: true, Trusted: true}}, ""},
		{"trusted usb peer after a lan responder", []DiscoveredDevice{
			{IP: "192.168.1.66", Transport: "lan", Reachable: true},
			{IP: "172.16.5.2", Transport: "usb", Reachable: true, Trusted: true},
		}, "172.16.5.2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev, ok := pickAutoSelectableDevice(tc.devices)
			if (tc.wantIP == "") == ok || dev.IP != tc.wantIP {
				t.Fatalf("picked %q ok=%v, want %q", dev.IP, ok, tc.wantIP)
			}
		})
	}
}

func TestHealthDoesNotProbeTheDevice(t *testing.T) {
	var hits atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(device.URL, "http://")})

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/health = %d", rec.Code)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("unauthenticated /health caused %d device requests", got)
	}
}
