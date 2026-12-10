package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A registered external MCP server is the only place where the bridge may
// reach a LAN host, so the target policy is pinned case by case.
func TestExtMCPTargetPolicy(t *testing.T) {
	useLocalInterfaceAddrs(t, "192.168.1.1/24")
	const tiiny = "192.168.42.2"
	cases := []struct {
		name, network, raw string
		mode               extMCPMode
		ok                 bool
	}{
		{"public https", "public", "https://mcp.example.com/mcp", extMCPPublic, true},
		{"public under all", "public", "https://mcp.example.com/mcp", extMCPAll, true},
		{"public under lan", "public", "https://mcp.example.com/mcp", extMCPLAN, false},
		{"public under off", "public", "https://mcp.example.com/mcp", extMCPOff, false},
		{"public plain http", "public", "http://mcp.example.com/mcp", extMCPPublic, false},
		{"public private ip", "public", "https://10.0.0.5/mcp", extMCPPublic, false},
		{"public localhost", "public", "https://localhost/mcp", extMCPPublic, false},
		{"lan ipv4", "lan", "http://192.168.1.50:9895/mcp", extMCPLAN, true},
		{"lan ipv6 ula", "lan", "http://[fd00::5]:9895/mcp", extMCPLAN, true},
		{"lan https", "lan", "https://10.1.2.3:8443/mcp", extMCPLAN, true},
		{"lan under all", "lan", "http://192.168.1.50:9895/mcp", extMCPAll, true},
		{"lan under public", "lan", "http://192.168.1.50:9895/mcp", extMCPPublic, false},
		{"lan under off", "lan", "http://192.168.1.50:9895/mcp", extMCPOff, false},
		{"lan hostname", "lan", "http://runner.lan:9895/mcp", extMCPLAN, false},
		{"lan loopback", "lan", "http://127.0.0.1:9895/mcp", extMCPLAN, false},
		{"lan ipv6 loopback", "lan", "http://[::1]:9895/mcp", extMCPLAN, false},
		{"lan metadata", "lan", "http://169.254.169.254:80/latest", extMCPLAN, false},
		{"lan link-local v6", "lan", "http://[fe80::1]:9895/mcp", extMCPLAN, false},
		{"lan cgnat", "lan", "http://100.64.0.1:9895/mcp", extMCPLAN, false},
		{"lan multicast", "lan", "http://224.0.0.1:9895/mcp", extMCPLAN, false},
		{"lan unspecified", "lan", "http://0.0.0.0:9895/mcp", extMCPLAN, false},
		{"lan public ip", "lan", "http://8.8.8.8:9895/mcp", extMCPLAN, false},
		{"lan v4-mapped loopback", "lan", "http://[::ffff:127.0.0.1]:9895/mcp", extMCPLAN, false},
		{"lan interface ip", "lan", "http://192.168.1.1:9895/mcp", extMCPLAN, false},
		{"lan tiiny host", "lan", "http://192.168.42.2:9895/mcp", extMCPLAN, false},
		{"lan openwebui port", "lan", "http://192.168.1.50:9891/mcp", extMCPLAN, false},
		{"lan openwebui port zero", "lan", "http://192.168.1.50:09891/mcp", extMCPLAN, false},
		{"lan missing port", "lan", "http://192.168.1.50/mcp", extMCPLAN, false},
		{"lan non-numeric port", "lan", "http://192.168.1.50:abc/mcp", extMCPLAN, false},
		{"lan port zero", "lan", "http://192.168.1.50:0/mcp", extMCPLAN, false},
		{"lan userinfo", "lan", "http://user:pw@192.168.1.50:9895/mcp", extMCPLAN, false},
		{"lan ftp", "lan", "ftp://192.168.1.50:9895/mcp", extMCPLAN, false},
		{"lan zone", "lan", "http://[fd00::5%25eth0]:9895/mcp", extMCPLAN, false},
		{"unknown network", "wan", "https://mcp.example.com/mcp", extMCPAll, false},
	}
	for _, tc := range cases {
		_, err := validateExtURL(tc.network, tc.raw, tc.mode, tiiny)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %q err = %v, want ok=%v", tc.name, tc.raw, err, tc.ok)
		}
	}
}

// The Tiiny host may be configured as a URL or host:port; it is still refused.
func TestExtMCPTargetPolicyRefusesTiinyHostForms(t *testing.T) {
	for _, host := range []string{"192.168.42.2", "192.168.42.2:80", "http://192.168.42.2:80/"} {
		if _, err := validateExtURL("lan", "http://192.168.42.2:9895/mcp", extMCPLAN, host); err == nil {
			t.Errorf("tiiny host %q: target accepted", host)
		}
	}
}

func TestExtMCPLANTargetWarnsAboutPlainHTTP(t *testing.T) {
	plain, err := validateExtURL("lan", "http://192.168.1.50:9895/mcp", extMCPLAN, "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.warning() != extPlainHTTPWarning {
		t.Fatalf("plain http warning = %q", plain.warning())
	}
	secure, err := validateExtURL("lan", "https://192.168.1.50:9895/mcp", extMCPLAN, "")
	if err != nil {
		t.Fatal(err)
	}
	if secure.warning() != "" {
		t.Fatalf("https warning = %q", secure.warning())
	}
}

// The LAN client dials exactly the registered address, whatever the request
// URL says, uses no proxy and does not follow redirects.
func TestExtMCPLANClientDialsOnlyTheRegisteredAddress(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://192.168.1.60:9895/other", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	addr := netip.MustParseAddrPort(strings.TrimPrefix(server.URL, "http://"))
	client := newLANPinnedHTTPClient(5*time.Second, addr)

	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil || !transport.DisableKeepAlives {
		t.Fatalf("transport = %#v, want no proxy and no keep-alives", client.Transport)
	}
	resp, err := client.Get("http://192.168.1.50:9895/mcp")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || hits.Load() != 1 {
		t.Fatalf("status %d hits %d, want the registered address to answer", resp.StatusCode, hits.Load())
	}
	resp, err = client.Get("http://192.168.1.50:9895/redirect")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || hits.Load() != 2 {
		t.Fatalf("redirect: status %d hits %d, want the 302 itself", resp.StatusCode, hits.Load())
	}
}

func TestExtMCPLANClientRefusesTheOpenWebUIPort(t *testing.T) {
	client := newLANPinnedHTTPClient(time.Second, netip.MustParseAddrPort("127.0.0.1:9891"))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://192.168.1.50:9895/", nil)
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("dial to port 9891 succeeded")
	}
	if !strings.Contains(err.Error(), "9891") {
		t.Fatalf("err = %v", err)
	}
}
