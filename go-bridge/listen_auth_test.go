package main

import "testing"

func TestCheckListenAuth(t *testing.T) {
	cases := []struct {
		name     string
		listen   string
		token    string
		insecure string
		wantErr  bool
	}{
		{"loopback without token", "127.0.0.1:11435", "", "", false},
		{"ipv6 loopback without token", "[::1]:11435", "", "", false},
		{"localhost without token", "localhost:11435", "", "", false},
		{"all interfaces without token", "0.0.0.0:11435", "", "", true},
		{"empty host without token", ":11435", "", "", true},
		{"lan address without token", "192.168.1.1:11435", "", "", true},
		{"all interfaces with token", "0.0.0.0:11435", "admin-token", "", false},
		{"explicit insecure opt-out", "0.0.0.0:11435", "", "true", false},
		{"opt-out must be exactly true", "0.0.0.0:11435", "", "yes", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TIINY_INSECURE_NO_AUTH", tc.insecure)
			err := checkListenAuth(Config{ListenAddr: tc.listen, BridgeToken: tc.token})
			if (err != nil) != tc.wantErr {
				t.Fatalf("checkListenAuth(%q) error = %v, wantErr %v", tc.listen, err, tc.wantErr)
			}
		})
	}
}
