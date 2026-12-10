package main

import (
	"strings"
	"testing"
)

// The start line says whether a device key is set, never any part of it.
func TestStartLineHoldsNoPartOfTheDeviceKey(t *testing.T) {
	key := strings.Join([]string{"PLACEHOLDER", "DEVICE", "ZQXW9876"}, "-")
	line := startupListenLine(Config{ListenAddr: ":11435", TiinyAPIKey: key, BridgeToken: "test-admin-token"})

	for size := 4; size <= len(key); size++ {
		for start := 0; start+size <= len(key); start++ {
			if part := key[start : start+size]; strings.Contains(line, part) {
				t.Fatalf("start line holds %q of the device key: %s", part, line)
			}
		}
	}
	if !strings.Contains(line, "tiiny_key=set") {
		t.Fatalf("start line does not say the key is set: %s", line)
	}
	if strings.Contains(line, "test-admin-token") || !strings.Contains(line, "bridge_auth=true") {
		t.Fatalf("start line bridge_auth part wrong: %s", line)
	}
	if line := startupListenLine(Config{ListenAddr: ":11435"}); !strings.Contains(line, "tiiny_key=unset") {
		t.Fatalf("start line without a key: %s", line)
	}
}
