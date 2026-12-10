package main

import (
	"bytes"
	"context"
	"log"
	"net"
	"strings"
	"testing"
	"time"
)

// An SSRF refusal must not tell the caller which internal address a name
// resolved to: web_fetch hands the error text to the model and the client,
// which turned the router's resolver into a LAN DNS oracle. The address goes
// to the local debug log only.
func TestSSRFRefusalDoesNotEchoResolvedAddress(t *testing.T) {
	const internalIP = "10.20.30.40"
	var logs bytes.Buffer
	previousOutput, previousLevel := log.Writer(), getGlobalLogLevel()
	log.SetOutput(&logs)
	setGlobalLogLevel("debug")
	t.Cleanup(func() {
		log.SetOutput(previousOutput)
		setGlobalLogLevel(previousLevel)
	})

	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP(internalIP)}}, nil
	}
	dial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("a blocked address was dialed")
		return nil, nil
	}
	_, dialErr := safeDialContextFunc(false, lookup, dial)(context.Background(), "tcp", "nas.lan:80")
	_, clientErr := newSafePublicHTTPClientWithDial(time.Second, false, lookup, dial).Get("http://nas.lan/")
	for name, err := range map[string]error{"dial": dialErr, "client": clientErr} {
		if err == nil || !strings.Contains(err.Error(), "blocked by SSRF policy") {
			t.Fatalf("%s error = %v, want an SSRF refusal", name, err)
		}
		if strings.Contains(err.Error(), internalIP) {
			t.Fatalf("%s error echoes the resolved address: %v", name, err)
		}
	}
	if !strings.Contains(logs.String(), internalIP) {
		t.Fatalf("debug log does not name the blocked address: %q", logs.String())
	}
}
