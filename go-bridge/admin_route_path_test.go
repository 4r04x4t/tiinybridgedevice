package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAdminGateFollowsRewrittenAndCanonicalPaths(t *testing.T) {
	var deviceHits atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deviceHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
		DeviceIP:     strings.TrimPrefix(device.URL, "http://"),
	})
	const lan = "192.168.1.60:40000"

	clientCases := []struct {
		path string
		want int
	}{
		{"/api/v1/sys/reboot/", http.StatusUnauthorized},
		{"/manage/auth/sys/shutdown/", http.StatusUnauthorized},
		{"/manage/wifi/sys/reboot/", http.StatusUnauthorized},
		{"/api/v1//sys/reboot/", http.StatusBadRequest},
		{"/api/v1/x/../sys/reboot/", http.StatusBadRequest},
		{"/manage/auth/../../api/v1/sys/reboot/", http.StatusBadRequest},
		{"/manage/auth/./sys/reboot/", http.StatusBadRequest},
	}
	for _, tc := range clientCases {
		rec := authTestRequest(bridge, http.MethodPost, tc.path, `{}`, "client-token", lan)
		if rec.Code != tc.want {
			t.Errorf("client token POST %s = %d, want %d (%s)", tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
	if got := deviceHits.Load(); got != 0 {
		t.Fatalf("device received %d system requests from a client token", got)
	}

	wan := authTestRequest(bridge, http.MethodPost, "/manage/auth/sys/shutdown/", `{}`, "admin-token", "198.51.100.7:40000")
	if wan.Code != http.StatusForbidden || !strings.Contains(wan.Body.String(), "admin_lan_only") {
		t.Fatalf("admin from WAN on a rewritten system path = %d %s", wan.Code, wan.Body.String())
	}
	if got := deviceHits.Load(); got != 0 {
		t.Fatalf("device received a system request from WAN")
	}

	admin := authTestRequest(bridge, http.MethodGet, "/manage/auth/sys/status/", "", "admin-token", lan)
	if admin.Code != http.StatusOK || deviceHits.Load() != 1 {
		t.Fatalf("admin on LAN = %d, device hits = %d", admin.Code, deviceHits.Load())
	}
}

func TestIsAdminRouteTable(t *testing.T) {
	cases := map[string]bool{
		"/router/info":               true,
		"/router/about":              false,
		"/api/v1/sys/reboot/":        true,
		"/api/v1/sys":                true,
		"/manage/auth/sys/shutdown/": true,
		"/manage/wifi/sys/reboot/":   true,
		"/api/v1/models/unload_all":  true,
		"/manage/auth/login":         false,
		"/manage/wifi/scan":          false,
		"/api/v1/models":             false,
		"/v1/chat/completions":       false,
		"/api/v1/system-info":        false,
	}
	for path, want := range cases {
		if got := isAdminRoute(path); got != want {
			t.Errorf("isAdminRoute(%q) = %v, want %v", path, got, want)
		}
	}
}
