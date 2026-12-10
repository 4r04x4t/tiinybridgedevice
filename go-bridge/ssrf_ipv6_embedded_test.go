package main

import (
	"net"
	"testing"
)

// IPv6 transition addresses carry an IPv4 address inside. A private,
// loopback or metadata IPv4 address stays blocked in that form.
func TestSSRFBlocksPrivateIPv4InsideIPv6TransitionAddresses(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"64:ff9b::10.0.0.1", true},
		{"64:ff9b::127.0.0.1", true},
		{"64:ff9b::169.254.169.254", true},
		{"64:ff9b::192.168.1.1", true},
		{"64:ff9b::100.64.0.1", true},
		{"2002:c0a8:0101::1", true},
		{"2002:0a00:0001::", true},
		{"2002:a9fe:a9fe::1", true},
		{"::192.168.1.1", true},
		{"::10.1.2.3", true},
		{"::169.254.169.254", true},
		{"64:ff9b::8.8.8.8", false},
		{"2002:0808:0808::1", false},
		{"::8.8.8.8", false},
		{"2606:4700:4700::1111", false},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("bad fixture %q", tc.ip)
		}
		if got := isBlockedSSRFIP(ip); got != tc.blocked {
			t.Errorf("isBlockedSSRFIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
		if _, err := validatePublicFetchURL("https://["+tc.ip+"]/x", false); (err != nil) != tc.blocked {
			t.Errorf("validatePublicFetchURL(%s): err = %v, want blocked=%v", tc.ip, err, tc.blocked)
		}
	}
}
