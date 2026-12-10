package main

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
)

// useLocalInterfaceAddrs makes the SSRF check see the given interface
// addresses (CIDR notation) and counts how often it asked for them.
func useLocalInterfaceAddrs(t *testing.T, cidrs ...string) *atomic.Int32 {
	t.Helper()
	var addrs []net.Addr
	for _, cidr := range cidrs {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		addrs = append(addrs, &net.IPNet{IP: ip, Mask: network.Mask})
	}
	calls := &atomic.Int32{}
	previous := localInterfaceAddrs
	localInterfaceAddrs = func() ([]net.Addr, error) {
		calls.Add(1)
		return addrs, nil
	}
	resetLocalAddrCache()
	t.Cleanup(func() {
		localInterfaceAddrs = previous
		resetLocalAddrCache()
	})
	return calls
}

// The router's own public addresses (WAN IPv4, global IPv6 on br-lan) and
// the LAN hosts' global IPv6 addresses passed the SSRF deny-list, so
// web_fetch could reach LuCI on the WAN address or a LAN device over IPv6.
func TestSSRFBlocksLocalInterfaceAddresses(t *testing.T) {
	calls := useLocalInterfaceAddrs(t,
		"203.0.113.5/24",    // WAN IPv4 (documentation range)
		"2001:db8:1::1/64",  // global IPv6 on the LAN bridge
		"2001:db8:9::7/128", // a single global address
		"127.0.0.1/8",
		"2001:db8:f000::1/36", // too short a prefix: only the address itself
	)
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"203.0.113.5", true},
		{"::ffff:203.0.113.5", true},
		{"2001:db8:1::1", true},
		{"2001:db8:1::abcd", true}, // a LAN host on the on-link IPv6 prefix
		{"2001:db8:9::7", true},
		{"203.0.113.6", false}, // a public neighbour in the WAN IPv4 subnet
		{"2001:db8:2::1", false},
		{"2001:db8:9::8", false},
		{"198.51.100.7", false},
		{"2001:db8:f000::1", true},
		{"2001:db8:f000::2", false},
	}
	for _, c := range cases {
		if got := isBlockedSSRFIP(net.ParseIP(c.ip)); got != c.blocked {
			t.Errorf("isBlockedSSRFIP(%s) = %v, want %v", c.ip, got, c.blocked)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("interface addresses were read %d times, want 1 (cached)", n)
	}

	if _, err := validatePublicFetchURL("http://203.0.113.5/cgi-bin/luci", false); err == nil {
		t.Error("URL with the router's WAN address was accepted")
	}
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("2001:db8:1::abcd")}}, nil
	}
	dialed := false
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, context.Canceled
	}
	if _, err := safeDialContextFunc(false, lookup, dial)(context.Background(), "tcp", "device.example:80"); err == nil || dialed {
		t.Errorf("on-link global IPv6 target: err=%v dialed=%v", err, dialed)
	}
}

// A failing interface query keeps the last known list instead of opening
// the deny-list.
func TestSSRFLocalInterfaceCacheKeepsListOnError(t *testing.T) {
	useLocalInterfaceAddrs(t, "203.0.113.5/24")
	if !isBlockedSSRFIP(net.ParseIP("203.0.113.5")) {
		t.Fatal("WAN address not blocked")
	}
	localInterfaceAddrs = func() ([]net.Addr, error) { return nil, &net.OpError{Op: "route"} }
	expireLocalAddrCache()
	if !isBlockedSSRFIP(net.ParseIP("203.0.113.5")) {
		t.Fatal("WAN address unblocked after a failed interface query")
	}
}
