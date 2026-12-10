package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	matrixAdminToken  = "matrix-admin-token"
	matrixClientToken = "matrix-client-token"
	matrixKioskToken  = "matrix-kiosk-token"
	publicIPv4Remote  = "203.0.113.9:40000"
	publicIPv6Remote  = "[2001:db8::7]:40000"
)

// securityMatrix is a bridge with every kind of credential configured, in
// front of a fake device that records what reaches it.
type securityMatrix struct {
	bridge    *Bridge
	device    *requestLog
	ephemeral string
	remotes   int
}

func newSecurityMatrix(t *testing.T) *securityMatrix {
	t.Helper()
	m := &securityMatrix{device: &requestLog{}}
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.device.Add(r.Method + " " + r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"model-a","fullname":"model-a","status":"running"}]}`))
	}))
	t.Cleanup(device.Close)
	m.bridge = newRouteTestBridge(t, Config{
		BridgeToken:    matrixAdminToken,
		ClientTokens:   "alice=" + matrixClientToken + ":cloud=false",
		KioskToken:     matrixKioskToken,
		DeviceIP:       strings.TrimPrefix(device.URL, "http://"),
		OpenAIUpstream: device.URL + "/v1",
		AnthropicUp:    device.URL,
		OllamaUp:       device.URL,
	})
	token, _, err := issueEphemeralToken("matrix", time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	m.ephemeral = token
	t.Cleanup(func() {
		ephemeralMu.Lock()
		delete(ephemeralTokens, token)
		ephemeralMu.Unlock()
	})
	return m
}

// lanRemote returns a fresh LAN peer address, so that deliberate
// authentication failures never add up to a lockout of one address.
func (m *securityMatrix) lanRemote() string {
	m.remotes++
	return fmt.Sprintf("10.20.%d.%d:40000", m.remotes/250, m.remotes%250+1)
}

// do sends one request. The deadline only matters when a check is broken: a
// request that should have been refused must not hang in a streaming route.
func (m *securityMatrix) do(method, path, token, remote string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := httptest.NewRequest(method, path, strings.NewReader("{}")).WithContext(ctx)
	req.RemoteAddr = remote
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	m.bridge.ServeHTTP(rec, req)
	return rec
}

// adminRoutesUnderTest lists every exact admin route of the dispatcher plus
// one path for each prefix rule, so a newly registered route is covered
// without touching this test.
func adminRoutesUnderTest() []string {
	routes := []string{
		"/router/does-not-exist",
		"/router/telegram/approvals",
		"/router/modeltest",
		"/router/local-session/abc",
		"/router/research",
		"/router/agents",
		"/router/agents/reviewer",
		"/router/ext-mcp",
		"/router/ext-mcp/pc/pin",
		"/api/v1/sys",
		"/api/v1/sys/status",
		"/api/v1/sys/reboot/",
		"/manage/auth/sys/shutdown/",
		"/manage/wifi/sys/wifi/wifi_list",
		"/api/v1/models/unload_all",
	}
	for _, table := range []map[string]bridgeRouteKind{bridgeCoreRoutes, bridgeHFRoutes} {
		for path := range table {
			routes = append(routes, path)
		}
	}
	sort.Strings(routes)
	return routes
}

func assertRefused(t *testing.T, label string, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Errorf("%s: status = %d, want %d: %s", label, rec.Code, wantStatus, rec.Body.String())
		return
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Error.Message == "" || payload.Error.Type == "" || payload.Error.Code == "" {
		t.Errorf("%s: body is not an OpenAI error: %s", label, rec.Body.String())
		return
	}
	if wantCode != "" && payload.Error.Code != wantCode {
		t.Errorf("%s: error code = %q, want %q", label, payload.Error.Code, wantCode)
	}
}

func TestSecurityMatrixCoversTheAdminRoutes(t *testing.T) {
	routes := adminRoutesUnderTest()
	if len(routes) < 60 {
		t.Fatalf("only %d admin routes under test; the route tables moved", len(routes))
	}
	for _, path := range routes {
		if !isAdminRoute(path) {
			t.Errorf("%s is in the admin matrix but is not an admin route", path)
		}
	}
	if isAdminRoute("/router/about") {
		t.Errorf("/router/about must stay public")
	}
}

func TestSecurityMatrixAdminRoutesRefuseEveryNonAdminCredential(t *testing.T) {
	m := newSecurityMatrix(t)
	credentials := []struct {
		name       string
		token      string
		methods    []string
		public     string
		wantStatus int
		wantCode   string
	}{
		{name: "no token", methods: []string{http.MethodGet, http.MethodPost}, wantStatus: http.StatusUnauthorized},
		{name: "client token", token: matrixClientToken, methods: []string{http.MethodGet, http.MethodPost}, wantStatus: http.StatusUnauthorized},
		{name: "ephemeral token", token: m.ephemeral, methods: []string{http.MethodGet, http.MethodPost}, wantStatus: http.StatusUnauthorized},
		{name: "kiosk token", token: matrixKioskToken, methods: []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch},
			wantStatus: http.StatusForbidden, wantCode: "kiosk_read_only"},
		{name: "admin token from public IPv4", token: matrixAdminToken, methods: []string{http.MethodGet, http.MethodPost}, public: publicIPv4Remote,
			wantStatus: http.StatusForbidden, wantCode: "admin_lan_only"},
		{name: "admin token from public IPv6", token: matrixAdminToken, methods: []string{http.MethodGet, http.MethodPost}, public: publicIPv6Remote,
			wantStatus: http.StatusForbidden, wantCode: "admin_lan_only"},
	}
	m.device.Take()
	for _, path := range adminRoutesUnderTest() {
		t.Run(path, func(t *testing.T) {
			for _, credential := range credentials {
				for _, method := range credential.methods {
					remote := credential.public
					if remote == "" {
						remote = m.lanRemote()
					}
					rec := m.do(method, path, credential.token, remote)
					assertRefused(t, credential.name+" "+method, rec, credential.wantStatus, credential.wantCode)
				}
			}
		})
	}
	// None of the refused requests may have been passed on to the device.
	for _, entry := range m.device.Take() {
		if strings.Contains(entry, "/sys") || strings.Contains(entry, "unload_all") || !strings.HasPrefix(entry, "GET ") {
			t.Errorf("a refused admin request reached the device: %s", entry)
		}
	}
}

// The matrix above would also pass if the bridge refused everybody. The
// admin token from the LAN must get through.
func TestSecurityMatrixAdminTokenFromLANIsAccepted(t *testing.T) {
	m := newSecurityMatrix(t)
	for _, path := range []string{"/router/info", "/router/settings", "/router/route", "/router/autostart"} {
		if rec := m.do(http.MethodGet, path, matrixAdminToken, m.lanRemote()); rec.Code != http.StatusOK {
			t.Errorf("admin GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}
	rec := m.do(http.MethodGet, "/api/v1/sys/status", matrixAdminToken, m.lanRemote())
	if rec.Code != http.StatusOK || !containsAllStrings(m.device.Take(), []string{"GET /api/v1/sys/status"}) {
		t.Errorf("admin GET /api/v1/sys/status = %d, device did not receive it", rec.Code)
	}
}

func TestSecurityMatrixKioskTokenIsReadOnly(t *testing.T) {
	m := newSecurityMatrix(t)
	routes := []string{
		"/mcp",
		"/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/files", "/v1/batch", "/v1/models",
		"/anthropic/v1/messages",
		"/ollama/api/chat", "/ollama/api/pull",
		"/api/v1/models/model-a/start", "/api/v1/models/unload_all",
		"/manage/vault/files",
		"/a2a/tasks",
		"/webapp/8080/app",
		"/router/settings", "/router/route", "/router/autostart", "/router/webhooks", "/router/tokens/ephemeral",
		"/router/agents", "/router/config/import", "/router/factory-reset", "/router/vpn", "/router/wifi", "/router/time",
	}
	m.device.Take()
	for _, path := range routes {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			rec := m.do(method, path, matrixKioskToken, m.lanRemote())
			assertRefused(t, method+" "+path, rec, http.StatusForbidden, "kiosk_read_only")
		}
	}
	// Reading something that is not on the kiosk allowlist is refused too.
	for _, path := range []string{"/router/vpn", "/router/config/export", "/router/token", "/router/audit", "/api/v1/sys/wifi/wifi_list", "/api/v1/sys/reboot/", "/mcp"} {
		rec := m.do(http.MethodGet, path, matrixKioskToken, m.lanRemote())
		assertRefused(t, "GET "+path, rec, http.StatusForbidden, "kiosk_read_only")
	}
	if reached := m.device.Take(); len(reached) != 0 {
		t.Errorf("refused kiosk requests reached the device: %q", reached)
	}
	// What the kiosk is for still works.
	if rec := m.do(http.MethodGet, "/v1/models", matrixKioskToken, m.lanRemote()); rec.Code != http.StatusOK {
		t.Errorf("kiosk GET /v1/models = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := m.do(http.MethodGet, "/router/settings", matrixKioskToken, m.lanRemote()); rec.Code != http.StatusOK {
		t.Errorf("kiosk GET /router/settings = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestOpenWebUICredentialFileIsPrivateAfterRotation(t *testing.T) {
	previousDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = previousDir })

	var rejectUpdate atomic.Bool
	owui := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auths/signin":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"owui-session"}`))
		case "/api/v1/auths/update/password":
			if rejectUpdate.Load() {
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer owui.Close()
	target, err := url.Parse(owui.URL)
	if err != nil {
		t.Fatal(err)
	}
	const bootstrap = "bootstrap-only-for-test"
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:                   target.Hostname(),
		OllamaPort:                 target.Port(),
		OpenWebUIBootstrapEmail:    "boot@example.invalid",
		OpenWebUIBootstrapPassword: bootstrap,
	})
	base := bridge.openWebUIBase(bridge.activeDeviceURL())
	credPath := openWebUICredFilePath()
	readCred := func() (os.FileMode, string) {
		t.Helper()
		info, err := os.Stat(credPath)
		if err != nil {
			t.Fatalf("credential file: %v", err)
		}
		raw, err := os.ReadFile(credPath)
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			Password string `json:"password"`
			Pending  string `json:"pending_password"`
		}
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatalf("credential file is not JSON: %v", err)
		}
		// A freshly rotated password is stored as pending until a sign-in
		// proves it; either field may hold it.
		if saved.Pending != "" {
			return info.Mode().Perm(), saved.Pending
		}
		return info.Mode().Perm(), saved.Password
	}

	// A world-readable file left behind by an older build must not survive.
	if err := os.WriteFile(credPath, []byte(`{"email":"old@example.invalid","password":"old"}`), 0644); err != nil {
		t.Fatal(err)
	}
	_, rotated, err := bridge.rotateOpenWebUIBootstrap(context.Background(), base)
	if err != nil {
		t.Fatalf("rotation failed: %v", err)
	}
	mode, saved := readCred()
	if mode != 0600 {
		t.Errorf("credential file mode after rotation = %o, want 600", mode)
	}
	if saved != rotated || saved == bootstrap || len(saved) < 32 {
		t.Errorf("credential file does not hold the rotated password")
	}

	// When the device rejects the new password, the file is rolled back to
	// the bootstrap credential and stays private.
	rejectUpdate.Store(true)
	if _, _, err := bridge.rotateOpenWebUIBootstrap(context.Background(), base); err == nil {
		t.Fatalf("a rejected rotation was reported as success")
	}
	mode, saved = readCred()
	if mode != 0600 || saved != bootstrap {
		t.Errorf("after a rejected rotation: mode %o, bootstrap restored = %v; want 600 and true", mode, saved == bootstrap)
	}
}

func saveWebhookStore(t *testing.T) {
	t.Helper()
	webhooksMu.Lock()
	previous := webhookStore
	webhookStore = map[string]WebhookSub{}
	webhooksMu.Unlock()
	t.Cleanup(func() {
		webhooksMu.Lock()
		webhookStore = previous
		webhooksMu.Unlock()
	})
}

func TestWebhookRegistrationRefusesPrivateAddresses(t *testing.T) {
	saveWebhookStore(t)
	m := newSecurityMatrix(t)
	post := func(target string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"url": target})
		req := lanTestRequest(http.MethodPost, "/router/webhooks", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+matrixAdminToken)
		rec := httptest.NewRecorder()
		m.bridge.ServeHTTP(rec, req)
		return rec
	}
	private := []string{
		"http://127.0.0.1:8080/hook",
		"http://localhost/hook",
		"http://192.168.1.20/hook",
		"http://10.0.0.5:9000/hook",
		"http://172.16.4.4/hook",
		"http://169.254.169.254/latest/meta-data",
		"http://100.100.1.1/hook",
		"http://[::1]/hook",
		"http://[fd00::1]/hook",
		"http://[fe80::1]/hook",
		"http://router.local/hook",
		"http://service.internal/hook",
		"http://0.0.0.0/hook",
	}
	for _, target := range private {
		rec := post(target)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "SSRF policy") {
			t.Errorf("registering %s = %d %s, want 400 with the SSRF refusal", target, rec.Code, rec.Body.String())
		}
	}
	webhooksMu.Lock()
	stored := len(webhookStore)
	webhooksMu.Unlock()
	if stored != 0 {
		t.Fatalf("%d private webhook(s) were stored", stored)
	}
	// A public address is accepted (registration does not contact it).
	if rec := post("https://hooks.example.invalid/tiiny"); rec.Code != http.StatusOK {
		t.Fatalf("registering a public webhook = %d %s, want 200", rec.Code, rec.Body.String())
	}
	t.Run("error shape", func(t *testing.T) {
		rec := post("http://192.168.1.20/hook")
		assertRefused(t, "private webhook", rec, http.StatusBadRequest, "")
	})
}

func TestWebhookDeliveryRefusesPrivateAddresses(t *testing.T) {
	saveWebhookStore(t)
	var hits atomic.Int32
	arrived := make(chan struct{}, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		arrived <- struct{}{}
	}))
	defer receiver.Close()
	// The subscription is already stored, as after a settings import or a
	// change of the private-URL switch; delivery must check again.
	webhooksMu.Lock()
	webhookStore["wh_private"] = WebhookSub{ID: "wh_private", URL: receiver.URL + "/hook"}
	webhooksMu.Unlock()

	strict := newRouteTestBridge(t, Config{})
	strict.fireWebhookEvent("test.event", map[string]any{"n": 1})
	// The same event from a bridge that allows private URLs does arrive,
	// which proves that the receiver and the subscription work.
	lenient := newRouteTestBridge(t, Config{AllowPrivateURLs: true})
	lenient.fireWebhookEvent("test.event", map[string]any{"n": 2})
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatalf("the webhook was not delivered even with private URLs allowed")
	}
	time.Sleep(200 * time.Millisecond)
	if got := hits.Load(); got != 1 {
		t.Fatalf("receiver on a private address got %d deliveries, want 1 (only from the bridge that allows private URLs)", got)
	}
}

// headerValues flattens the headers an upstream received, for "this secret
// appears nowhere" checks.
func headerValues(h http.Header) string {
	var sb strings.Builder
	for name, values := range h {
		sb.WriteString(name + ": " + strings.Join(values, ",") + "\n")
	}
	return sb.String()
}

func TestCloudKeyAndClientCredentialNeverCross(t *testing.T) {
	const clientOwn, cloudKey = "client-own-credential-7f3a", "cloud-upstream-key-9c1e"
	cases := []struct {
		name       string
		path       string
		cfg        func(cloudURL string) Config
		clientName string
		wantHeader string
		wantValue  string
	}{
		{name: "openai", path: "/v1/chat/completions", clientName: "codex", wantHeader: "Authorization", wantValue: "Bearer " + cloudKey,
			cfg: func(cloudURL string) Config {
				return Config{CloudOpenAIUpstream: cloudURL, CloudOpenAIAPIKey: cloudKey}
			}},
		{name: "anthropic", path: "/anthropic/v1/messages", clientName: "claude", wantHeader: "x-api-key", wantValue: cloudKey,
			cfg: func(cloudURL string) Config {
				return Config{CloudAnthropicUpstream: cloudURL, CloudAnthropicAPIKey: cloudKey}
			}},
	}
	for _, tc := range cases {
		for _, credentialHeader := range []string{"Authorization", "x-api-key"} {
			t.Run(tc.name+" via "+credentialHeader, func(t *testing.T) {
				var cloudSeen, localSeen []http.Header
				cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					cloudSeen = append(cloudSeen, r.Header.Clone())
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"cloud","choices":[{"message":{"role":"assistant","content":"from cloud"}}],"content":[{"type":"text","text":"from cloud"}]}`))
				}))
				defer cloud.Close()
				local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						localSeen = append(localSeen, r.Header.Clone())
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"local","choices":[{"message":{"role":"assistant","content":"from local"}}],"content":[{"type":"text","text":"from local"}],"data":[{"fullname":"m","status":"running"}]}`))
				}))
				defer local.Close()
				cfg := tc.cfg(cloud.URL)
				cfg.ClientTokens = tc.clientName + "=" + clientOwn + ":cloud=true,stay=local-only-token:cloud=false"
				cfg.OpenAIUpstream, cfg.AnthropicUp, cfg.OllamaUp = local.URL+"/v1", local.URL, local.URL
				bridge := newRouteTestBridge(t, cfg)
				setTestRouteMode(t, bridge, tc.clientName, routeModeCloud)

				send := func(token string) *httptest.ResponseRecorder {
					req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`))
					if credentialHeader == "Authorization" {
						req.Header.Set("Authorization", "Bearer "+token)
					} else {
						req.Header.Set("x-api-key", token)
					}
					rec := httptest.NewRecorder()
					bridge.ServeHTTP(rec, req)
					return rec
				}

				// The cloud client: its request goes to the cloud with the
				// cloud key, and its own credential stays behind.
				if rec := send(clientOwn); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "from cloud") {
					t.Fatalf("cloud request = %d %s", rec.Code, rec.Body.String())
				}
				if len(cloudSeen) != 1 || len(localSeen) != 0 {
					t.Fatalf("cloud saw %d requests, local saw %d; want 1 and 0", len(cloudSeen), len(localSeen))
				}
				if got := cloudSeen[0].Get(tc.wantHeader); got != tc.wantValue {
					t.Errorf("cloud %s = %q, want the cloud key", tc.wantHeader, got)
				}
				if strings.Contains(headerValues(cloudSeen[0]), clientOwn) {
					t.Errorf("the client's own credential was forwarded to the cloud: %s", headerValues(cloudSeen[0]))
				}

				// The local-only client: its request stays local and the
				// cloud key is never shown to the device.
				if rec := send("local-only-token"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "from local") {
					t.Fatalf("local request = %d %s", rec.Code, rec.Body.String())
				}
				if len(cloudSeen) != 1 || len(localSeen) != 1 {
					t.Fatalf("after the local request cloud saw %d, local saw %d; want 1 and 1", len(cloudSeen), len(localSeen))
				}
				if strings.Contains(headerValues(localSeen[0]), cloudKey) {
					t.Errorf("the cloud key was sent to the local device: %s", headerValues(localSeen[0]))
				}
			})
		}
	}
}

func TestClientTokenCannotTakeAnotherClientsRoute(t *testing.T) {
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from cloud"}}]}`))
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			localHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from local"}}],"data":[{"fullname":"m","status":"running"}]}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:         matrixAdminToken,
		ClientTokens:        "alice=alice-token:cloud=true,bob=bob-token:cloud=true",
		OpenAIUpstream:      local.URL + "/v1",
		AnthropicUp:         local.URL,
		OllamaUp:            local.URL,
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-upstream-key",
	})
	setTestRouteMode(t, bridge, "alice", routeModeCloud)

	chat := func(token, claimedClient string) string {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		if claimedClient != "" {
			req.Header.Set("X-Tiiny-Client", claimedClient)
		}
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("chat as %q claiming %q = %d %s", token, claimedClient, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	if body := chat("alice-token", ""); !strings.Contains(body, "from cloud") || cloudHits.Load() != 1 {
		t.Fatalf("alice's own cloud route does not work: %s", body)
	}
	for _, claim := range []string{"alice", "Alice", " alice "} {
		body := chat("bob-token", claim)
		if !strings.Contains(body, "from local") || cloudHits.Load() != 1 {
			t.Fatalf("bob claiming X-Tiiny-Client %q was routed like alice (cloud hits %d): %s", claim, cloudHits.Load(), body)
		}
	}
	if localHits.Load() != 3 {
		t.Fatalf("local device saw %d chat requests, want bob's 3", localHits.Load())
	}
	if got := bridge.routes.Get("bob").Mode; got != routeModeLocal {
		t.Fatalf("bob's route mode changed to %q", got)
	}
}
