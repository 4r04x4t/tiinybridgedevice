package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// uciReplies answers "uci add" with a section name and fails every command
// line that starts with failPrefix.
func uciReplies(failPrefix string) func(string) ([]byte, error) {
	return func(line string) ([]byte, error) {
		if failPrefix != "" && strings.HasPrefix(line, failPrefix) {
			return []byte("uci: Entry not found"), errors.New("exit status 1")
		}
		if line == "uci add network wireguard_wg0" {
			return []byte("cfg0a1b2c\n"), nil
		}
		return nil, nil
	}
}

func TestWireGuardSetupServerRejectsInvalidInput(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	bridge := newRouteTestBridge(t, Config{})
	cases := []struct{ body, code string }{
		{`{"action":"setup_server","address":"not an address"}`, "invalid_address"},
		{`{"action":"setup_server","address":"10.66.66.1"}`, "invalid_address"},
		{`{"action":"setup_server","address":"10.66.66.1/24\nlist addresses 0.0.0.0/0"}`, "invalid_address"},
		{`{"action":"setup_server","address":"10.66.66.1/33"}`, "invalid_address"},
		{`{"action":"setup_server","listen_port":0}`, "invalid_listen_port"},
		{`{"action":"setup_server","listen_port":-1}`, "invalid_listen_port"},
		{`{"action":"setup_server","listen_port":65536}`, "invalid_listen_port"},
	}
	for _, tc := range cases {
		rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", tc.body)
		assertOpenAIErrorReply(t, rec, http.StatusBadRequest, tc.code)
	}
	if len(commands.lines()) != 0 {
		t.Fatalf("invalid input reached the router: %v", commands.lines())
	}
}

func TestWireGuardSetupServerAppliesDefaultsAndValidInput(t *testing.T) {
	commands := stubWireGuard(t, uciReplies("uci delete network.wg0.addresses"))
	bridge := newRouteTestBridge(t, Config{})

	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"setup_server"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("a failing optional delete must not fail the setup: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		"uci set network.wg0.listen_port=51820", "uci add_list network.wg0.addresses=10.66.66.1/24",
		"uci commit firewall", "/etc/init.d/firewall reload",
	} {
		if !commands.ran(want) {
			t.Errorf("setup did not run %q", want)
		}
	}

	commands = stubWireGuard(t, uciReplies(""))
	rec = serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"setup_server","address":"fd00:66::1/64","listen_port":65535}`)
	if rec.Code != http.StatusOK || !commands.ran("uci set firewall.allow_wg.dest_port=65535") || !commands.ran("uci add_list network.wg0.addresses=fd00:66::1/64") {
		t.Fatalf("valid input was not applied: %d %v", rec.Code, commands.lines())
	}
}

func TestWireGuardSetupServerReportsTheFirstFailedCommand(t *testing.T) {
	for _, failing := range []string{"uci set network.wg0.private_key", "uci commit network", "/etc/init.d/firewall reload"} {
		commands := stubWireGuard(t, uciReplies(failing))
		bridge := newRouteTestBridge(t, Config{})
		rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"setup_server"}`)
		assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "wireguard_setup_failed")
		if strings.Contains(rec.Body.String(), `"ok"`) || strings.Contains(rec.Body.String(), testWGPrivateKey) {
			t.Fatalf("%s: reply claims success or leaks the private key: %s", failing, rec.Body.String())
		}
		if !commands.ran("uci revert network") || !commands.ran("uci revert firewall") {
			t.Fatalf("%s: staged changes were not reverted: %v", failing, commands.lines())
		}
		if failing == "uci commit network" && commands.ran("/etc/init.d/network reload") {
			t.Fatalf("the network was reloaded after a failed commit")
		}
	}
}

func TestWireGuardAddPeerFailsWhenTheRouterDidNotAddIt(t *testing.T) {
	for _, failing := range []string{"uci add network wireguard_wg0", "uci add_list network.cfg0a1b2c.allowed_ips", "uci commit network"} {
		commands := stubWireGuard(t, uciReplies(failing))
		bridge := newRouteTestBridge(t, Config{})
		rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"laptop"}`)
		assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "wireguard_peer_failed")
		for _, leaked := range []string{"client_conf", "qr_svg", testWGPrivateKey, "PrivateKey"} {
			if strings.Contains(rec.Body.String(), leaked) {
				t.Fatalf("%s: reply for a peer that does not exist contains %q", failing, leaked)
			}
		}
		if !commands.ran("uci revert network") {
			t.Fatalf("%s: staged peer was not reverted", failing)
		}
	}
}

func TestWireGuardAddPeerRegistersAndReturnsConfig(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	bridge := newRouteTestBridge(t, Config{DynDNSDomain: "home.example.invalid"})
	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"laptop"}`)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"peer_registered":true`) || !strings.Contains(body, `Endpoint = home.example.invalid:51820`) {
		t.Fatalf("status = %d body = %s", rec.Code, body)
	}
	if !commands.ran("uci set network.cfg0a1b2c.public_key="+testWGPublicKey) || !commands.ran("uci commit network") {
		t.Fatalf("peer was not written to uci: %v", commands.lines())
	}
}

func TestWireGuardEndpointRejectsControlCharacters(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	bridge := newRouteTestBridge(t, Config{DynDNSDomain: "home.example.invalid\nPostUp = touch /tmp/owned"})
	rec := serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"laptop"}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_endpoint")

	rec = serveHandler(bridge.handleRouterVPN, http.MethodPost, "/router/vpn", `{"action":"add_peer","peer_name":"laptop","endpoint":"vpn.example.invalid\tx"}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_endpoint")
	if len(commands.lines()) != 0 {
		t.Fatalf("a rejected endpoint still changed the router: %v", commands.lines())
	}
}

func TestDynDNSSettingsRejectControlCharactersInDomain(t *testing.T) {
	bridge := newSettingsBridge(t)
	rec := serveHandler(bridge.handleRouterDynDNS, http.MethodPost, "/router/dyndns", `{"provider":"duckdns","domain":"home\nPostUp = x"}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_dyndns_domain")
	if bridge.cfg.DynDNSDomain != "" {
		t.Fatal("a rejected domain was stored")
	}
}
