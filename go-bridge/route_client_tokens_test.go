//go:build !mips && !mipsle

package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestRouteListShowsConfiguredClientTokenNames(t *testing.T) {
	spec := "codex=tok-c1, Claude=tok-c2:rpm=5:cloud=true,broken,=tok-x,empty=, codex=tok-c3"
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: spec})
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	modes := routeListing(t, bridge, "admin-token")

	for client, mode := range map[string]string{"codex": routeModeCloud, "claude": routeModeLocal, "admin": routeModeLocal} {
		if modes[client] != mode {
			t.Errorf("route of %q = %q, want %q (all: %v)", client, modes[client], mode, modes)
		}
	}
	for _, name := range []string{"broken", "", "empty", "Claude"} {
		if _, listed := modes[name]; listed {
			t.Errorf("%q is listed although it is not a usable client token name: %v", name, modes)
		}
	}
	rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "admin-token", lanTestRemoteAddr)
	for _, secret := range []string{"tok-c1", "tok-c2", "tok-c3", "tok-x", "rpm="} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("route listing leaks %q: %s", secret, rec.Body.String())
		}
	}
}
