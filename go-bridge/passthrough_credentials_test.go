package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// passthroughDevice is a stand-in device that records the credentials of
// the last request it received.
type passthroughDevice struct {
	mu            sync.Mutex
	authorization string
	apiKey        string
	hits          int
	server        *httptest.Server
}

func newPassthroughDevice(t *testing.T) *passthroughDevice {
	t.Helper()
	device := &passthroughDevice{}
	device.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device.mu.Lock()
		device.authorization = r.Header.Get("Authorization")
		device.apiKey = r.Header.Get("x-api-key")
		device.hits++
		device.mu.Unlock()
		_, _ = w.Write([]byte("device-ok"))
	}))
	t.Cleanup(device.server.Close)
	return device
}

func (d *passthroughDevice) received(t *testing.T) (authorization, apiKey string) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hits != 1 {
		t.Fatalf("the device received %d requests, want 1", d.hits)
	}
	return d.authorization, d.apiKey
}

func (d *passthroughDevice) bridge(t *testing.T, cfg Config, deviceToken string) *Bridge {
	t.Helper()
	target, _ := url.Parse(d.server.URL)
	cfg.DeviceIP = target.Host
	cfg.Timeout = 2 * time.Second
	bridge := newRouteTestBridge(t, cfg)
	if deviceToken != "" {
		bridge.auth.Set(deviceToken)
	}
	return bridge
}

func (d *passthroughDevice) webAppPath() string {
	target, _ := url.Parse(d.server.URL)
	return "/webapp/" + target.Port() + "/status"
}

func passthroughRequest(path, header, credential string) *http.Request {
	req := lanTestRequest(http.MethodGet, path, nil)
	if header != "" {
		req.Header.Set(header, credential)
	}
	return req
}

func TestPassthroughNeverForwardsABridgeCredential(t *testing.T) {
	secured := Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}
	cases := []struct {
		name       string
		lan        bool
		header     string
		credential string
	}{
		{"LAN passthrough, client token as bearer", true, "Authorization", "Bearer client-token"},
		{"LAN passthrough, client token as x-api-key", true, "x-api-key", "client-token"},
		{"LAN passthrough, admin token", true, "Authorization", "Bearer admin-token"},
		{"webapp proxy, client token as bearer", false, "Authorization", "Bearer client-token"},
		{"webapp proxy, admin token as x-api-key", false, "x-api-key", "admin-token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := newPassthroughDevice(t)
			cfg := secured
			cfg.LanPassthrough = tc.lan
			bridge := device.bridge(t, cfg, "device-session")
			path := "/v1/models"
			if !tc.lan {
				path = device.webAppPath()
			}
			rec := httptest.NewRecorder()

			bridge.ServeHTTP(rec, passthroughRequest(path, tc.header, tc.credential))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
			}
			authorization, apiKey := device.received(t)
			if authorization != "Bearer device-session" || apiKey != "" {
				t.Fatalf("device received Authorization %q and x-api-key %q; want only the bridge's device token", authorization, apiKey)
			}
		})
	}
}

func TestPassthroughSendsNoCredentialWithoutADeviceToken(t *testing.T) {
	device := newPassthroughDevice(t)
	bridge := device.bridge(t, Config{BridgeToken: "admin-token", LanPassthrough: true}, "")
	rec := httptest.NewRecorder()

	bridge.ServeHTTP(rec, passthroughRequest("/v1/models", "Authorization", "Bearer admin-token"))

	if authorization, apiKey := device.received(t); authorization != "" || apiKey != "" {
		t.Fatalf("device received Authorization %q and x-api-key %q; the bridge token must not leave the bridge", authorization, apiKey)
	}
}

func TestPassthroughInOpenModeKeepsTheCallersDeviceKey(t *testing.T) {
	device := newPassthroughDevice(t)
	bridge := device.bridge(t, Config{LanPassthrough: true}, "device-session")
	rec := httptest.NewRecorder()

	bridge.ServeHTTP(rec, passthroughRequest("/v1/models", "Authorization", "Bearer callers-device-key"))

	if authorization, _ := device.received(t); authorization != "Bearer callers-device-key" {
		t.Fatalf("open mode: device received %q, want the caller's own device key", authorization)
	}
}

func TestTiinyOSCompatListenerKeepsTheCallersCredential(t *testing.T) {
	device := newPassthroughDevice(t)
	bridge := device.bridge(t, Config{BridgeToken: "admin-token"}, "device-session")
	handler := bridge.newTiinyOSVHostHandler("")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, passthroughRequest("/api/v1/sys/status", "Authorization", "Bearer tiinyos-session"))
	if authorization, _ := device.received(t); authorization != "Bearer tiinyos-session" {
		t.Fatalf("TiinyOS compat: device received %q, want the desktop client's own session", authorization)
	}

	device.mu.Lock()
	device.hits = 0
	device.mu.Unlock()
	rec = httptest.NewRecorder()
	// The token is added only for a desktop vhost request on an ordinary
	// path (see tiinyos_compat_token_test.go).
	desktopRequest := passthroughRequest("/kb/status", "", "")
	desktopRequest.Host = "kb.api.tiiny"
	handler.ServeHTTP(rec, desktopRequest)
	if authorization, _ := device.received(t); !strings.HasSuffix(authorization, "device-session") {
		t.Fatalf("TiinyOS compat without a credential: device received %q, want the bridge's device token", authorization)
	}
}
