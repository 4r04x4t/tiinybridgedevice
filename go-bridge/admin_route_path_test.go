package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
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

// deviceSystemProbe is a harmless read below the device's system API.
const deviceSystemProbe = "/api/v1/sys/status"

// deviceSystemRoutes are paths that end at the device's system API through a
// route that is a client route otherwise, or in a spelling that a server on
// the device may resolve to it. port is the device's control port.
func deviceSystemRoutes(port string) []string {
	var routes []string
	for _, forwarding := range []string{
		"/webapp/" + port, "/webapp/0" + port, "/ollama", "/anthropic",
		"/manage/vault", "/manage/connector", "/manage/agents", "/manage/p8800",
	} {
		routes = append(routes, forwarding+deviceSystemProbe)
	}
	for _, spelling := range []string{
		"/" + deviceSystemProbe,
		"/." + deviceSystemProbe,
		"/v1/.." + deviceSystemProbe,
		"/v1/%2e%2e" + deviceSystemProbe,
		strings.ToUpper(deviceSystemProbe),
		"/%61pi/v1/sys/status",
		"/api%2Fv1%2Fsys%2Fstatus",
		"/api%5Cv1%5Csys%5Cstatus",
	} {
		routes = append(routes, spelling, "/webapp/"+port+spelling)
	}
	// The last one leaves the tree again only for a server that resolves dot
	// segments; one that reads the path as written still finds it.
	return append(routes, "/webapp/"+port+"/api/v1/x/../sys/status", "/webapp/"+port+"/api/v1/sys",
		"/webapp/"+port+deviceSystemProbe+"/../../../x")
}

// The admin decision follows the path the device receives: no route and no
// spelling gives another token, or a peer outside the LAN, the device's
// system API.
func TestDeviceSystemAPINeedsAdminOnEveryRoute(t *testing.T) {
	m := newSecurityMatrix(t)
	port := m.bridge.deviceURL.Port()
	m.device.Take()
	for _, path := range deviceSystemRoutes(port) {
		for name, token := range map[string]string{"client": matrixClientToken, "ephemeral": m.ephemeral} {
			assertRefused(t, name+" token "+path, m.do(http.MethodPost, path, token, m.lanRemote()), http.StatusUnauthorized, "")
		}
		assertRefused(t, "public peer "+path, m.do(http.MethodPost, path, matrixAdminToken, publicIPv4Remote), http.StatusForbidden, "admin_lan_only")
		if reached := m.device.Take(); len(reached) != 0 {
			t.Errorf("%s: a refused request reached the device: %q", path, reached)
		}
	}

	// The passthrough itself stays a client route, and the admin on the LAN
	// still gets through it to the system API.
	for path, token := range map[string]string{
		"/webapp/" + port + "/status":         matrixClientToken,
		"/webapp/" + port + deviceSystemProbe: matrixAdminToken,
	} {
		rec := m.do(http.MethodGet, path, token, m.lanRemote())
		if reached := m.device.Take(); rec.Code != http.StatusOK || len(reached) != 1 {
			t.Errorf("GET %s = %d %s, device received %q; want 200 and one request", path, rec.Code, rec.Body.String(), reached)
		}
	}
}

// The access checks read the path of a request. A target without a path never
// passes on what else it holds: the device gets the path that was checked.
func TestDeviceReceivesOnlyThePathThatWasChecked(t *testing.T) {
	m := newSecurityMatrix(t)
	upgrade := map[string]string{"Connection": "Upgrade", "Upgrade": "websocket"}
	for _, tc := range []struct {
		name           string
		lanPassthrough bool
		handler        http.Handler
		headers        map[string]string
	}{
		{"protocol upgrade", false, m.bridge, upgrade},
		{"LAN passthrough", true, m.bridge, nil},
		{"TiinyOS relay", false, m.bridge.newTiinyOSVHostHandler(""), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.bridge.cfg.LanPassthrough = tc.lanPassthrough
			m.device.Take()
			req := lanTestRequest(http.MethodGet, "/", nil)
			req.URL = &url.URL{Opaque: "http://device" + deviceSystemProbe}
			req.Header.Set("Authorization", "Bearer "+matrixClientToken)
			for name, value := range tc.headers {
				req.Header.Set(name, value)
			}
			tc.handler.ServeHTTP(httptest.NewRecorder(), req)
			if reached := m.device.Take(); !equalStrings(reached, []string{"GET /"}) {
				t.Errorf("device received %q, want only the empty path", reached)
			}
		})
	}
}

// The device's firmware upgrade service has a port of its own. It is not a
// web app, so the passthrough opens it to the admin only, however the port is
// written.
func TestWebAppPassthroughKeepsTheFirmwarePortAdminOnly(t *testing.T) {
	m := newSecurityMatrix(t)
	for _, path := range []string{"/webapp/5555", "/webapp/5555/", "/webapp/5555/status", "/webapp/05555/", "/webapp/+5555/"} {
		if !isAdminRoute(path) || !isAuditedChange(http.MethodPost, path) {
			t.Errorf("%s: admin route = %v, audited = %v, want both", path, isAdminRoute(path), isAuditedChange(http.MethodPost, path))
			continue
		}
		assertRefused(t, "client token "+path, m.do(http.MethodPost, path, matrixClientToken, m.lanRemote()), http.StatusUnauthorized, "")
	}
	// A port with trailing characters is no port: the check and the proxy
	// must not read it differently.
	rec := m.do(http.MethodPost, "/webapp/5555x/", matrixClientToken, m.lanRemote())
	assertRefused(t, "malformed port", rec, http.StatusBadRequest, "invalid_port")
}

// The audit trail names the route the admin called, not the shorter path the
// device received.
func TestWebAppPassthroughAuditKeepsTheRequestedPath(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	m := newSecurityMatrix(t)
	path := "/webapp/" + m.bridge.deviceURL.Port() + deviceSystemProbe

	if rec := m.do(http.MethodPost, path, matrixAdminToken, m.lanRemote()); rec.Code != http.StatusOK {
		t.Fatalf("admin POST = %d %s", rec.Code, rec.Body.String())
	}

	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Actor != "admin" || recs[0].Path != path {
		t.Fatalf("audit records = %+v, want one by the admin for %s", recs, path)
	}
}
