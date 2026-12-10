package main

import (
	"context"
	"strings"
	"testing"
)

// A chat is stored on Telegram's servers, so /wg_peer must never put a
// WireGuard private key into it. Without the device's public key the bot
// does not create a peer at all: the key pair it would generate could only
// be handed over through the chat.
func TestTelegramWGPeerWithoutPublicKeyCreatesNoKeyAndNoPeer(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	bridge := newRouteTestBridge(t, Config{})

	for _, text := range []string{"/wg_peer laptop", "/wg_peer laptop not-a-key"} {
		reply, handled := bridge.handleTGAdminCommand(context.Background(), text)
		if !handled {
			t.Fatalf("%s was not handled", text)
		}
		if strings.Contains(reply, testWGPrivateKey) || strings.Contains(reply, "PrivateKey") {
			t.Fatalf("%s: reply carries a private key: %s", text, reply)
		}
		if !strings.Contains(reply, "WebUI") || !strings.Contains(reply, "/wg_peer") {
			t.Fatalf("%s: reply does not explain the safe ways: %s", text, reply)
		}
	}
	if commands.ran("uci add") {
		t.Fatalf("a peer was created without the device's public key: %v", commands.lines())
	}
}

// With the device's public key the peer is registered and the reply holds
// the configuration with a placeholder instead of a private key, and no QR
// code (a QR code of a placeholder key is of no use and would not fit).
func TestTelegramWGPeerWithPublicKeyRegistersThePeer(t *testing.T) {
	commands := stubWireGuard(t, uciReplies(""))
	bridge := newRouteTestBridge(t, Config{})

	reply, handled := bridge.handleTGAdminCommand(context.Background(), "/wg_peer my laptop "+testWGPublicKey)
	if !handled {
		t.Fatal("/wg_peer was not handled")
	}
	if !commands.ran("uci set network.cfg0a1b2c.public_key="+testWGPublicKey) ||
		!commands.ran("uci set network.cfg0a1b2c.description=my laptop") {
		t.Fatalf("peer was not registered with the given key and name: %v", commands.lines())
	}
	for _, want := range []string{`"peer_registered": true`, `"client_conf"`, "[Interface]"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("reply lacks %q: %s", want, reply)
		}
	}
	for _, leaked := range []string{testWGPrivateKey, "qr_svg", "<svg"} {
		if strings.Contains(reply, leaked) {
			t.Fatalf("reply contains %q: %s", leaked, reply)
		}
	}
}

// A reply that cannot be parsed (for example one cut off by the in-process
// size cap) is never passed on as it is: it could hold a private key.
func TestRedactWireGuardPeerSecretsFailsClosed(t *testing.T) {
	ctx := context.Background()
	cut := `{"allowed_ip":"10.66.66.2/32","client_conf":"[Interface]\nPrivateKey = ` + testWGPrivateKey
	if got := redactWireGuardPeerSecrets(ctx, cut); strings.Contains(got, testWGPrivateKey) || strings.Contains(got, "client_conf") {
		t.Fatalf("truncated reply passed through: %s", got)
	}
	whole := `{"ok":true,"client_conf":"[Interface]\nPrivateKey = ` + testWGPrivateKey + `\nAddress = 10.66.66.2/32\n","qr_svg":"<svg/>"}`
	got := redactWireGuardPeerSecrets(ctx, whole)
	if strings.Contains(got, testWGPrivateKey) || strings.Contains(got, "qr_svg") || !strings.Contains(got, "Address = 10.66.66.2/32") {
		t.Fatalf("parsed reply not redacted: %s", got)
	}
	errReply := `{"error":{"message":"peer was not added","type":"server_error","code":"wireguard_peer_failed"}}`
	if got := redactWireGuardPeerSecrets(ctx, errReply); !strings.Contains(got, "wireguard_peer_failed") {
		t.Fatalf("error reply lost: %s", got)
	}
}
