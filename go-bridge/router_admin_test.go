package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWireGuardAddPeerValidation(t *testing.T) {
	binDir := t.TempDir()
	fakeWG := filepath.Join(binDir, "wg")
	if err := os.WriteFile(fakeWG, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	useStubPrograms(t, binDir)

	bridge := newRouteTestBridge(t, Config{})
	validKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	shortKey := base64.StdEncoding.EncodeToString(make([]byte, 31))
	tests := []struct {
		name       string
		peerName   string
		clientKey  string
		allowedIP  string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "bad CIDR",
			peerName:   "laptop",
			clientKey:  validKey,
			allowedIP:  "not-a-prefix",
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_allowed_ip",
		},
		{
			name:       "bad key length",
			peerName:   "laptop",
			clientKey:  shortKey,
			allowedIP:  "10.66.66.2/32",
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_client_pubkey",
		},
		{
			name:       "newline in name",
			peerName:   "laptop\nuci set",
			clientKey:  validKey,
			allowedIP:  "10.66.66.2/32",
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_peer_name",
		},
		{
			name:       "valid input without uci",
			peerName:   "laptop",
			clientKey:  validKey,
			allowedIP:  "10.66.66.2/32",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "wireguard_unavailable",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{
				"action":        "add_peer",
				"peer_name":     test.peerName,
				"client_pubkey": test.clientKey,
				"allowed_ip":    test.allowedIP,
			})
			if err != nil {
				t.Fatal(err)
			}
			req := lanTestRequest(http.MethodPost, "/router/vpn", strings.NewReader(string(body)))
			rec := httptest.NewRecorder()

			bridge.handleRouterVPN(rec, req)

			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, test.wantStatus)
			}
			if test.wantCode == "" {
				return
			}
			var payload struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Error.Code != test.wantCode {
				t.Fatalf("error code = %q, want %q", payload.Error.Code, test.wantCode)
			}
		})
	}
}
