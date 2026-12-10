package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// uciShowNetwork is what `uci -q show network` prints on a router with two
// peers. The lan section's allowed_ips is not a peer's and must not count.
const uciShowNetwork = `network.loopback=interface
network.lan=interface
network.lan.allowed_ips='10.66.66.4/32'
network.wg0=interface
network.wg0.proto='wireguard'
network.wg0.addresses='10.66.66.1/24'
network.@wireguard_wg0[0]=wireguard_wg0
network.@wireguard_wg0[0].description='phone'
network.@wireguard_wg0[0].allowed_ips='10.66.66.2/32'
network.peer_laptop=wireguard_wg0
network.peer_laptop.allowed_ips='10.66.66.3/32' 'fd00:66::3/128'
`

func peerAddrReplies(show string, showErr error) func(string) ([]byte, error) {
	return func(line string) ([]byte, error) {
		switch line {
		case "uci -q show network":
			return []byte(show), showErr
		case "uci add network wireguard_wg0":
			return []byte("cfg0a1b2c\n"), nil
		}
		return nil, nil
	}
}

func TestWireGuardAddPeerTakesTheNextFreeAddress(t *testing.T) {
	commands := stubWireGuard(t, peerAddrReplies(uciShowNetwork, nil))
	bridge := newRouteTestBridge(t, Config{})

	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"tablet","client_pubkey":"`+testWGPublicKey+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allowed_ip":"10.66.66.4/32"`) {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !commands.ran("uci add_list network.cfg0a1b2c.allowed_ips=10.66.66.4/32") {
		t.Fatalf("peer did not get the next free address: %v", commands.lines())
	}
}

func TestWireGuardAddPeerRefusesAnAddressInUse(t *testing.T) {
	for _, allowed := range []string{"10.66.66.2/32", "10.66.66.0/24", "fd00:66::3/128", "10.66.66.1/32", "0.0.0.0/0"} {
		commands := stubWireGuard(t, peerAddrReplies(uciShowNetwork, nil))
		bridge := newRouteTestBridge(t, Config{})
		body := `{"action":"add_peer","peer_name":"tablet","client_pubkey":"` + testWGPublicKey + `","allowed_ip":"` + allowed + `"}`
		rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", body)
		assertOpenAIErrorReply(t, rec, http.StatusConflict, "wireguard_address_in_use")
		if commands.ran("uci add ") {
			t.Fatalf("%s: a conflicting peer was added: %v", allowed, commands.lines())
		}
	}

	commands := stubWireGuard(t, peerAddrReplies(uciShowNetwork, nil))
	bridge := newRouteTestBridge(t, Config{})
	body := `{"action":"add_peer","peer_name":"tablet","client_pubkey":"` + testWGPublicKey + `","allowed_ip":"10.66.66.9/32"}`
	if rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", body); rec.Code != http.StatusOK ||
		!commands.ran("uci add_list network.cfg0a1b2c.allowed_ips=10.66.66.9/32") {
		t.Fatalf("a free explicit address was not used: %d %v", rec.Code, commands.lines())
	}
}

func TestWireGuardAddPeerReportsAFullSubnet(t *testing.T) {
	show := "network.wg0=interface\nnetwork.wg0.addresses='10.66.66.1/30'\nnetwork.p=wireguard_wg0\nnetwork.p.allowed_ips='10.66.66.2/32'\n"
	commands := stubWireGuard(t, peerAddrReplies(show, nil))
	bridge := newRouteTestBridge(t, Config{})
	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","client_pubkey":"`+testWGPublicKey+`"}`)
	assertOpenAIErrorReply(t, rec, http.StatusConflict, "wireguard_subnet_full")
	if commands.ran("uci add ") {
		t.Fatalf("a peer was added to a full subnet: %v", commands.lines())
	}
}

func TestWireGuardAddPeerStopsWhenThePeersCannotBeRead(t *testing.T) {
	commands := stubWireGuard(t, peerAddrReplies("", errors.New("exit status 1")))
	bridge := newRouteTestBridge(t, Config{})
	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","client_pubkey":"`+testWGPublicKey+`"}`)
	assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "wireguard_peer_failed")
	if commands.ran("uci add ") {
		t.Fatalf("a peer was added without checking the existing ones: %v", commands.lines())
	}
}
