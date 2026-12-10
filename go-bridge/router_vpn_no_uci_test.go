package main

import (
	"net/http"
	"strings"
	"testing"
)

// A host with wg but without uci (not an OpenWrt router) cannot register a
// peer, so it must not hand out a client config for one.
func TestWireGuardAddPeerWithoutUCIAnswersUnavailable(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	routerHasCommand = func(name string) bool { return name == "wg" }
	keysGenerated := false
	wgKeyPair = func() (string, string, error) {
		keysGenerated = true
		return testWGPrivateKey, testWGPublicKey, nil
	}
	bridge := newRouteTestBridge(t, Config{DynDNSDomain: "home.example.invalid"})

	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"laptop"}`)

	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "wireguard_unavailable")
	for _, leaked := range []string{"client_conf", "qr_svg", "PrivateKey", testWGPrivateKey, "peer_registered"} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("reply for an unregistered peer contains %q: %s", leaked, rec.Body.String())
		}
	}
	if keysGenerated || len(commands.lines()) != 0 {
		t.Fatalf("keys generated = %v, commands = %v; nothing may run without uci", keysGenerated, commands.lines())
	}
}
