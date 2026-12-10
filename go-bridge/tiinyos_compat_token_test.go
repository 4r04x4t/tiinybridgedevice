package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// compatTokenCase is one request to a TiinyOS compat listener and whether
// the bridge's device token may be added to it.
type compatTokenCase struct {
	name      string
	path      string
	host      string
	headers   map[string]string
	localAddr net.Addr
	wantToken bool
}

func (c compatTokenCase) request() *http.Request {
	req := passthroughRequest(c.path, "", "")
	req.Host = c.host
	for name, value := range c.headers {
		req.Header.Set(name, value)
	}
	if c.localAddr != nil {
		req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, c.localAddr))
	}
	return req
}

// listenerAddr is the address a compat listener accepted the connection on
// (a documentation address; nothing is dialled).
var listenerAddr = &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 80}

func compatTokenCases() []compatTokenCase {
	return []compatTokenCase{
		{name: "desktop vhost request", path: "/kb/status", host: "kb.api.tiiny", wantToken: true},
		{name: "bare api vhost with port", path: "/api/v1/models", host: "api.tiiny:80", wantToken: true},
		{name: "navigation from the address bar", path: "/kb/status", host: "kb.api.tiiny",
			headers: map[string]string{"Sec-Fetch-Site": "none"}, wantToken: true},
		{name: "listener's own IP literal", path: "/kb/status", host: "198.51.100.7", localAddr: listenerAddr, wantToken: true},
		{name: "cross-site browser request with Origin", path: "/kb/status", host: "kb.api.tiiny",
			headers: map[string]string{"Origin": "http://attacker.example"}},
		{name: "cross-site fetch metadata", path: "/kb/status", host: "kb.api.tiiny",
			headers: map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{name: "same-site fetch metadata", path: "/kb/status", host: "kb.api.tiiny",
			headers: map[string]string{"Sec-Fetch-Site": "same-site"}},
		{name: "DNS rebinding host", path: "/kb/status", host: "attacker.example"},
		{name: "look-alike host", path: "/kb/status", host: "evilapi.tiiny"},
		{name: "IP literal that is not the listener's", path: "/kb/status", host: "203.0.113.9", localAddr: listenerAddr},
		{name: "device system path", path: "/api/v1/sys/reboot", host: "api.tiiny"},
		{name: "device system root", path: "/api/v1/sys", host: "api.tiiny"},
		{name: "device system path in upper case", path: "/API/V1/SYS/reboot", host: "api.tiiny"},
		{name: "ambiguous system path", path: "/api/v1//sys/reboot", host: "api.tiiny"},
		{name: "unload all", path: "/api/v1/models/unload_all", host: "api.tiiny"},
		// The relay passes the path on verbatim and an upstream such as
		// nginx merges slashes and resolves dot segments, so a path that
		// only becomes a system path there must not get the token either.
		{name: "leading double slash", path: "//api/v1/sys/reboot", host: "api.tiiny"},
		{name: "dot-dot segment before the prefix", path: "/x/../api/v1/sys/reboot", host: "api.tiiny"},
		{name: "percent-encoded dot-dot segment", path: "/x/%2e%2e/api/v1/sys/reboot", host: "api.tiiny"},
		{name: "dot segment before the prefix", path: "/./api/v1/sys/reboot", host: "api.tiiny"},
		{name: "empty segment in an ordinary path", path: "/kb//status", host: "kb.api.tiiny"},
		{name: "backslash separators", path: "/api\\v1\\sys\\reboot", host: "api.tiiny"},
		{name: "ordinary path with a trailing slash", path: "/kb/status/", host: "kb.api.tiiny", wantToken: true},
		{name: "root path", path: "/", host: "api.tiiny", wantToken: true},
	}
}

// The compat listeners take no bridge credential, so the bridge's device
// token may only be added to a genuine TiinyOS desktop request for an
// ordinary path: never to a browser's cross-site or DNS-rebinding request
// and never to a device system path.
func TestTiinyOSCompatAddsTheDeviceTokenOnlyForDesktopRequests(t *testing.T) {
	for _, c := range compatTokenCases() {
		t.Run(c.name, func(t *testing.T) {
			device := newPassthroughDevice(t)
			bridge := device.bridge(t, Config{BridgeToken: "admin-token"}, "device-session")
			rec := httptest.NewRecorder()
			bridge.newTiinyOSVHostHandler("").ServeHTTP(rec, c.request())

			authorization, _ := device.received(t)
			if gotToken := strings.HasSuffix(authorization, "device-session"); gotToken != c.wantToken {
				t.Fatalf("device received Authorization %q, want the device token: %v", authorization, c.wantToken)
			}
		})
	}
}

// A credential the caller sent itself still reaches the device unchanged,
// also on a system path and from a browser.
func TestTiinyOSCompatStillForwardsTheCallersOwnSession(t *testing.T) {
	device := newPassthroughDevice(t)
	bridge := device.bridge(t, Config{BridgeToken: "admin-token"}, "device-session")
	req := compatTokenCase{path: "/api/v1/sys/status", host: "attacker.example",
		headers: map[string]string{"Origin": "http://attacker.example"}}.request()
	req.Header.Set("Authorization", "Bearer tiinyos-session")

	bridge.newTiinyOSVHostHandler("").ServeHTTP(httptest.NewRecorder(), req)

	if authorization, _ := device.received(t); authorization != "Bearer tiinyos-session" {
		t.Fatalf("device received %q, want the caller's own session", authorization)
	}
}

// The firmware upgrade relay (:5555) is a device system service: the
// bridge never adds its device token there.
func TestTiinyOSUpgradeRelayNeverAddsTheDeviceToken(t *testing.T) {
	device := newPassthroughDevice(t)
	bridge := device.bridge(t, Config{BridgeToken: "admin-token"}, "device-session")
	req := compatTokenCase{path: "/upgrade", host: "upgrade.api.tiiny:5555"}.request()

	bridge.newTiinyOSUpgradeHandler("").ServeHTTP(httptest.NewRecorder(), req)

	if authorization, _ := device.received(t); authorization != "" {
		t.Fatalf("upgrade relay: device received Authorization %q, want none", authorization)
	}
}
