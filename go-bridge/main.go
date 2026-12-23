package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	ListenAddr                 string
	LocalDomain                string
	Lang                       string // default UI language; applied process-wide by newBridge
	OfflineMode                bool
	LanPassthrough             bool
	TailscaleOnly              bool
	DeviceIP                   string
	WifiIP                     string
	OpenAIUpstream             string
	AnthropicUp                string
	OllamaUp                   string
	CloudOpenAIUpstream        string
	CloudAnthropicUpstream     string
	CloudOpenAIAPIKey          string
	CloudAnthropicAPIKey       string
	OllamaPort                 string
	OllamaMaxModelGB           int
	OpenWebUIEmail             string
	OpenWebUIPassword          string
	OpenWebUIBootstrapEmail    string
	OpenWebUIBootstrapPassword string
	AllowPrivateURLs           bool
	ComputePlan                string
	TiinyAPIKey                string
	TiinyPassword              string
	BridgeToken                string
	ClientTokens               string
	KioskToken                 string
	ResponsesMode              string
	PinnedModel                string
	PinInterval                time.Duration
	PinForceReload             bool
	WebTools                   bool
	AgentScheduler             bool   // run agent schedule:* and event:* triggers (opt-in)
	ScheduleUTCOffset          string // fixed "+HH:MM" offset for schedule times; the router has no tzdata
	MaxOutputTokens            int
	MaxContextChars            int
	MaxBodyBytes               int64
	MaxJSONValues              int // JSON values a request body may hold before it is decoded (0 = body cap / 16)
	ModelMap                   string
	DefaultModel               string
	HelperModel                string
	VisionModel                string
	FallbackChain              string
	MockModel                  bool
	Timeout                    time.Duration
	HFTimeout                  time.Duration // response-header timeout for hf.co/ models (OpenWebUI); 0 = defaultHFTimeout
	HFMakeRoom                 string        // off | ollama | all: what the bridge frees when an hf.co/ model does not fit (empty = ollama)
	TLSCert                    string
	TLSKey                     string
	TLSAuto                    bool
	DynDNSProvider             string
	DynDNSDomain               string
	DynDNSToken                string
	DynDNSInterval             time.Duration
	IdleUnloadMinutes          int
	TGToken                    string
	TGAllowedUsers             string
	TGAdminUsers               string
	TGModel                    string
	TGMode                     string
	TGWebhookSecret            string
	AuditPersist               bool
	TiinyOSCompat              bool
	TiinyOSUDPAddr             string
	TiinyOSDiscoveryAddr       string
	TiinyOSHTTPAddr            string
	TiinyOSUpgradeAddr         string
	MCPStdio                   bool
	MCPURL                     string
	ExtMCP                     string // off | lan | public | all (TIINY_EXT_MCP)
	routeStatePath             string
	Debug                      bool
}

type Bridge struct {
	cfg              Config
	openaiURL        *url.URL
	anthroURL        *url.URL
	ollamaURL        *url.URL
	deviceURL        *url.URL
	wifiURL          *url.URL
	state            *TransportState
	npuSem           chan struct{}
	heap             *heapReleaser // nil without a memory limit
	bodyBudget       *bodyBudget
	adminSem         chan struct{}
	longSlots        map[string]chan struct{} // per-path limits of the long-running admin routes
	owuiMu           sync.Mutex
	owuiSignInMu     sync.Mutex // serializes credential load, first-use rotation and sign-in
	owuiKnownUp      time.Time
	owuiStarting     chan struct{}
	owuiSessionToken string
	owuiAuthOK       bool
	owuiLockdownOK   bool      // OpenWebUI confirmed the last sign-up lockdown
	owuiOnBootstrap  bool      // signed in with the bootstrap login; rotation is still owed
	owuiRotateAfter  time.Time // earliest time for the next rotation attempt
	owuiLastErr      string    // why the last sign-in failed; empty after a success
	tokens           *TokenStats
	auth             *AuthStore
	routes           *ClientRouteStore
	authFailures     *AuthFailureLimiter
	agents           *AgentStore
	agentJobsAdopt   sync.Once // loads the job files of an earlier process
	httpClient       *http.Client
	hfHTTPClient     *http.Client // httpClient with the longer hf.co/ header timeout
	makeRoomMu       sync.Mutex   // one hf.co/ make-room round at a time
	authRefreshMu    sync.Mutex
	lastAuthRefresh  time.Time
	authHoldUntil    time.Time // guarded by authRefreshMu, like lastAuthRefresh
	passwords        devicePasswords
	healthRegistry   *HealthRegistry
	circuits         *CircuitBreakers
	localSessions    *LocalSessionStore
	bridgeAlertSink  func(string, string)
}

func newBridge(cfg Config) (*Bridge, error) {
	ou, err := url.Parse(strings.TrimRight(cfg.OpenAIUpstream, "/"))
	if err != nil {
		return nil, fmt.Errorf("invalid openai upstream: %w", err)
	}
	au, err := url.Parse(strings.TrimRight(cfg.AnthropicUp, "/"))
	if err != nil {
		return nil, fmt.Errorf("invalid anthropic upstream: %w", err)
	}
	olu, err := url.Parse(strings.TrimRight(cfg.OllamaUp, "/"))
	if err != nil {
		return nil, fmt.Errorf("invalid ollama upstream: %w", err)
	}

	var du *url.URL
	if cfg.DeviceIP != "" {
		du, err = url.Parse("http://" + strings.TrimSpace(cfg.DeviceIP))
		if err != nil {
			return nil, fmt.Errorf("invalid device ip: %w", err)
		}
	}

	var wu *url.URL
	if cfg.WifiIP != "" {
		wu, err = url.Parse("http://" + strings.TrimSpace(cfg.WifiIP))
		if err != nil {
			return nil, fmt.Errorf("invalid wifi ip: %w", err)
		}
	}
	if _, err := parseScheduleUTCOffset(cfg.ScheduleUTCOffset); err != nil {
		return nil, err
	}
	if err := checkExtMCPSetting(cfg); err != nil {
		return nil, err
	}
	if !validHFMakeRoom(cfg.HFMakeRoom) {
		return nil, fmt.Errorf("invalid --hf-make-room %q: use off, ollama or all", cfg.HFMakeRoom)
	}

	transport := &http.Transport{
		DialContext: outboundDialContext(&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}),
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: cfg.Timeout, // No total Client.Timeout so SSE streams are never killed mid-flight
	}

	applyDefaultLanguage(cfg.Lang)
	routes := newClientRouteStore()
	routePath := cfg.routeStatePath
	if routePath == "" {
		stateDir, stateErr := ensurePrivateStateDir()
		if stateErr != nil {
			log.Printf("[route-state] private state unavailable; keeping routes in memory: %v", stateErr)
		} else {
			routePath = filepath.Join(stateDir, "routes.json")
		}
	}
	if routePath != "" {
		if err := routes.load(routePath); err != nil {
			log.Printf("[route-state] unable to load %s; keeping recovered in-memory state: %v", routePath, err)
		}
	}
	bridge := &Bridge{
		cfg:          cfg,
		openaiURL:    ou,
		anthroURL:    au,
		ollamaURL:    olu,
		deviceURL:    du,
		wifiURL:      wu,
		state:        &TransportState{activeTransport: "default"},
		tokens:       &TokenStats{},
		routes:       routes,
		authFailures: NewAuthFailureLimiter(),
		npuSem:       make(chan struct{}, 1),
		heap:         newHeapReleaser(),
		bodyBudget:   newBodyBudget(effectiveMaxBodyBytes(cfg)),
		adminSem:     make(chan struct{}, 2),
		longSlots:    newLongRunningSlots(),
		auth:         newAuthStore(cfg.TiinyAPIKey),
		agents:       newAgentStore(),
		httpClient:   &http.Client{Transport: transport},
		hfHTTPClient: newHFHTTPClient(transport, cfg.HFTimeout),
	}
	bridge.hfHTTPClient.Transport = &hfMakeRoomTransport{base: bridge.hfHTTPClient.Transport.(*http.Transport), bridge: bridge}
	bridge.healthRegistry = newHealthRegistry(bridge)
	bridge.circuits = NewCircuitBreakers()
	bridge.localSessions = newLocalSessionStore()
	return bridge, nil
}

func randID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// startupListenLine is the log line written when the server starts.
// It says only whether the device key is set: a part of a key in a log is a
// part of a secret in every log copy and bug report.
func startupListenLine(cfg Config) string {
	return fmt.Sprintf("tiiny-bridge (Go) listening on %s -> openai=%s responses_mode=%s tiiny_key=%s bridge_auth=%v repo=%s",
		cfg.ListenAddr, cfg.OpenAIUpstream, cfg.ResponsesMode, setOrUnset(cfg.TiinyAPIKey), cfg.BridgeToken != "", projectRepoURL)
}

func setOrUnset(secret string) string {
	if secret == "" {
		return "unset"
	}
	return "set"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (b *Bridge) acquireAdminSlot(ctx context.Context) bool {
	if b.adminSem == nil {
		return true
	}
	select {
	case b.adminSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(10 * time.Second):
		return false
	}
}

func (b *Bridge) releaseAdminSlot() {
	if b.adminSem == nil {
		return
	}
	select {
	case <-b.adminSem:
	default:
	}
}

func detectClientName(r *http.Request) string {
	if name, _ := r.Context().Value(requestClientNameKey{}).(string); name != "" {
		return name
	}
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	for _, known := range []string{"codex", "claude", "cursor", "opencode", "antigravity", "telegram", "curl", "python", "mozilla", "openai", "reqwest", "node", "undici", "go-http-client", "axios", "httpx", "okhttp"} {
		if strings.Contains(ua, known) {
			if known == "mozilla" {
				return "webui"
			}
			if known == "reqwest" {
				return "codex"
			}
			return known
		}
	}
	if ua == "" {
		return "unknown"
	}
	return "other"
}

// Client names the bridge assigns to a caller that carries none of its own.
// Route modes are stored per name, so these callers need a stable one.
const (
	clientNameAdmin = "admin" // admin bridge token without X-Tiiny-Client
	clientNameLocal = "local" // open mode without X-Tiiny-Client
)

// clientTokenName names the caller for per-client state: route mode, model
// aliases and cloud usage. A client or ephemeral token is named by the token.
// A caller that may name itself (see selfNamedClient) is named by its
// X-Tiiny-Client header or, without one, "admin" or "local". Only a request
// with an unnamed credential is left with a name derived from its address.
func (b *Bridge) clientTokenName(r *http.Request) string {
	tok := extractClientBearerOrKey(r)
	if client, ok := matchClientTokenInList(b.cfg.ClientTokens, tok); ok {
		return client
	}
	if entry, ok := matchEphemeralToken(tok); ok && strings.TrimSpace(entry.Name) != "" {
		return strings.ToLower(strings.TrimSpace(entry.Name))
	}
	if name, ok := b.selfNamedClient(r); ok {
		return name
	}
	identity := requestRemoteIP(r.RemoteAddr) + "\x00" + strings.ToLower(strings.TrimSpace(r.Header.Get("User-Agent")))
	sum := sha256.Sum256([]byte(identity))
	return "anonymous-" + hex.EncodeToString(sum[:6])
}

// selfNamedClient returns the name of a caller that is trusted to choose it:
// the holder of the admin token, and anyone in open mode, where no route is
// restricted anyway. A scoped token never is, or it could take over another
// client's route by sending that client's name.
func (b *Bridge) selfNamedClient(r *http.Request) (string, bool) {
	fallback := ""
	if b.isAdminRequest(r) {
		fallback = clientNameAdmin
	} else if !b.bridgeAuthConfigured() {
		fallback = clientNameLocal
	}
	if fallback == "" {
		return "", false
	}
	if client := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Tiiny-Client"))); client != "" {
		return client, true
	}
	return fallback, true
}

func (b *Bridge) isAdminRequest(r *http.Request) bool {
	tok := extractClientBearerOrKey(r)
	return b.cfg.BridgeToken != "" &&
		subtle.ConstantTimeCompare([]byte(tok), []byte(b.cfg.BridgeToken)) == 1
}

// callerIsAdmin reports whether the request may use admin-only features, such
// as admin-only MCP tools and agent tools: it carries the admin bridge token,
// or the bridge runs in open mode, where every route is already unrestricted.
// Every such decision goes through here, so that they cannot drift apart.
func (b *Bridge) callerIsAdmin(r *http.Request) bool {
	return !b.bridgeAuthConfigured() || b.isAdminRequest(r)
}

type requestClientNameKey struct{}

func rememberRequestClientName(r *http.Request, name string) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return
	}
	*r = *r.WithContext(context.WithValue(r.Context(), requestClientNameKey{}, name))
}

func extractClientBearerOrKey(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return strings.TrimSpace(r.Header.Get("x-api-key"))
}

func matchClientTokenInList(spec, tok string) (string, bool) {
	name, _, _, ok := parseClientTokenLimits(spec, tok)
	return name, ok
}

func normalizeErrorBytes(status int, raw []byte) []byte {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err == nil {
		if errObj, ok := parsed["error"].(map[string]any); ok {
			if _, hasMsg := errObj["message"]; hasMsg {
				return raw
			}
		}
	}

	msg := strings.TrimSpace(string(raw))
	code := fmt.Sprintf("http_%d", status)
	if parsed != nil {
		if m, ok := parsed["message"].(string); ok && m != "" {
			msg = m
		} else if d, ok := parsed["detail"].(string); ok && d != "" {
			msg = d
		} else if e, ok := parsed["error"].(string); ok && e != "" {
			msg = e
		}
		if r, ok := parsed["reason"].(string); ok && r != "" {
			code = r
		} else if c, ok := parsed["code"].(string); ok && c != "" {
			code = c
		} else if e, ok := parsed["error"].(string); ok && e != "" {
			code = e
		}
	}
	if msg == "" {
		msg = fmt.Sprintf("Upstream HTTP %d", status)
	}

	errType := "invalid_request_error"
	switch {
	case status == 401:
		errType = "authentication_error"
	case status == 429:
		errType = "rate_limit_error"
	case status >= 500:
		errType = "server_error"
	}

	out, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
	return out
}

func normalizeModelsBytes(raw []byte) ([]byte, error) {
	var items []any
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		if data, ok := obj["data"].([]any); ok {
			items = data
		} else if models, ok := obj["models"].([]any); ok {
			items = models
		}
	} else {
		var arr []any
		if err2 := json.Unmarshal(raw, &arr); err2 != nil {
			return nil, err
		}
		items = arr
	}

	now := time.Now().Unix()
	normalized := make([]map[string]any, 0, len(items))
	for _, it := range items {
		switch v := it.(type) {
		case string:
			normalized = append(normalized, map[string]any{
				"id":       v,
				"object":   "model",
				"created":  now,
				"owned_by": "tiiny",
			})
		case map[string]any:
			id, _ := v["id"].(string)
			if id == "" {
				id, _ = v["model"].(string)
			}
			if id == "" {
				id, _ = v["name"].(string)
			}
			if id == "" {
				id = "unknown"
			}
			entry := map[string]any{
				"id":       id,
				"object":   "model",
				"created":  now,
				"owned_by": "tiiny",
			}
			if c, ok := v["created"].(float64); ok {
				entry["created"] = int64(c)
			}
			if ob, ok := v["owned_by"].(string); ok && ob != "" {
				entry["owned_by"] = ob
			}
			for _, extra := range []string{"supports_chat", "context_length", "max_context_length", "type"} {
				if val, ok := v[extra]; ok {
					entry[extra] = val
				}
			}
			normalized = append(normalized, entry)
		}
	}

	return json.Marshal(map[string]any{
		"object": "list",
		"data":   normalized,
	})
}

func (b *Bridge) checkBridgeAuth(r *http.Request) bool {
	if b.isKioskCredential(r) {
		return b.kioskRequestAllowed(r)
	}
	if !b.bridgeAuthConfigured() {
		return true
	}
	tok := extractClientBearerOrKey(r)
	if tok == "" {
		return false
	}
	if b.isAdminRequest(r) {
		if client := strings.TrimSpace(r.Header.Get("X-Tiiny-Client")); client != "" {
			rememberRequestClientName(r, client)
		}
		return true
	}
	// Only the admin bridge token opens admin routes. Without one configured
	// they are closed to every scoped token rather than open to all of them.
	if isAdminRoute(r.URL.Path) {
		return false
	}
	if name, ok := matchClientTokenInList(b.cfg.ClientTokens, tok); ok {
		rememberRequestClientName(r, name)
		return true
	}
	entry, ok := matchEphemeralToken(tok)
	if ok {
		rememberRequestClientName(r, entry.Name)
	}
	return ok
}

func isAdminRoute(path string) bool {
	if path == "/router/about" {
		return false
	}
	return strings.HasPrefix(path, "/router/") ||
		isDeviceSystemPath(path) ||
		strings.Contains(path, "/unload_all")
}

// deviceRewritePrefixes are client paths that the dispatcher rewrites onto the
// device's /api/v1/ tree (see dispatchBridgeProtocolRoute and
// dispatchManagedBridgePath). The admin decision must be made on the path
// the device will actually receive.
var deviceRewritePrefixes = []string{"/manage/auth/", "/manage/wifi/"}

// deviceSystemTree is the device's system API: power, settings, storage.
const deviceSystemTree = "/api/v1/sys/"

// deviceUpgradePort is the device's firmware upgrade service. It is part of
// the device's control plane, not a web app.
const deviceUpgradePort = 5555

// isDeviceSystemPath reports a path that can end at the device's system API
// or its firmware upgrade service. Several client routes forward the rest of
// their path to the device, so the tree counts wherever it starts, and in
// every spelling a server on the device may resolve to it: with empty or dot
// segments, backslashes or upper-case letters. Dot segments behind the tree do
// not lead out of it, because a server may also take the path as written.
func isDeviceSystemPath(p string) bool {
	for _, prefix := range deviceRewritePrefixes {
		if strings.HasPrefix(p, prefix) {
			p = "/api/v1/" + strings.TrimPrefix(p, prefix)
			break
		}
	}
	written := strings.ReplaceAll(strings.ToLower(p), `\`, "/") + "/"
	return strings.Contains(written, deviceSystemTree) ||
		strings.Contains(path.Clean("/"+written)+"/", deviceSystemTree) ||
		webAppPort(p) == deviceUpgradePort
}

// controlPlanePrefixes are the path trees guarded by prefix checks.
var controlPlanePrefixes = []string{"/api/", "/manage/", "/router/"}

// hasAmbiguousControlPath reports control-plane paths with empty or dot
// segments. The bridge never cleans the request path, so such a path could
// pass a prefix check here and still be resolved to a guarded path upstream.
func hasAmbiguousControlPath(path string) bool {
	guarded := false
	for _, prefix := range controlPlanePrefixes {
		guarded = guarded || strings.HasPrefix(path, prefix)
	}
	if !guarded {
		return false
	}
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// internalRemoteAddr is the peer address of requests the bridge sends to
// itself (see newInternalRequest). They never cross a socket, so they are
// marked as loopback explicitly.
const internalRemoteAddr = "127.0.0.1:0"

// newInternalRequest builds a request that the bridge serves to itself
// through ServeHTTP, for features that reuse an HTTP route in-process.
func newInternalRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = internalRemoteAddr
	return req
}

// isLANOrLoopback reports whether the peer is on loopback, a private or
// link-local network, or the Tailscale/CGNAT range. An empty or unparsable
// address is an unknown peer and is never treated as local.
func isLANOrLoopback(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	// Allow Tailscale / CGNAT 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	return false
}

// applyUpstreamAuth authenticates a request to the device. The device token
// the bridge holds is authoritative. Without one, the caller's own key is
// passed on only when it can be a device key (see forwardableDeviceKey).
func (b *Bridge) applyUpstreamAuth(dst *http.Request, src *http.Request) {
	if tiinyTok := b.auth.Get(); tiinyTok != "" {
		dst.Header.Set("Authorization", "Bearer "+tiinyTok)
		return
	}
	if credential := b.forwardableDeviceKey(src); credential != "" {
		dst.Header.Set("Authorization", credential)
	}
}

// bridgeAuthConfigured reports whether callers must authenticate to the
// bridge; without any bridge credential it runs in open mode.
func (b *Bridge) bridgeAuthConfigured() bool {
	return b.cfg.BridgeToken != "" || b.cfg.ClientTokens != "" || b.cfg.KioskToken != ""
}

// forwardableDeviceKey returns the Authorization value to pass upstream from
// the caller's request, or "". Once the bridge has credentials of its own,
// what the caller sent is a bridge credential and must never reach the
// device. A claude.ai subscription OAuth token is never forwarded at all.
func (b *Bridge) forwardableDeviceKey(src *http.Request) string {
	if b.bridgeAuthConfigured() || hasSubscriptionOAuthToken(src) {
		return ""
	}
	if _, minted := matchEphemeralToken(extractClientBearerOrKey(src)); minted {
		return ""
	}
	if auth := src.Header.Get("Authorization"); auth != "" {
		return auth
	}
	if key := src.Header.Get("x-api-key"); key != "" {
		return "Bearer " + key
	}
	return ""
}

func joinUpstreamURL(base *url.URL, reqPath string, rawQuery string) string {
	basePath := strings.TrimRight(base.Path, "/")
	targetPath := reqPath
	if basePath != "" && !strings.HasPrefix(reqPath, basePath+"/") && reqPath != basePath {
		targetPath = basePath + reqPath
	}
	u := *base
	u.Path = targetPath
	u.RawQuery = rawQuery
	return u.String()
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer b.recoverHTTPPanic(w, r)
	start := time.Now()
	applySecurityHeaders(w, r.URL.Path == "/" || r.URL.Path == "/ui")

	if b.handlePublicHTTPRoute(w, r) {
		return
	}
	setBridgeRequestID(w, r)
	if b.handleBridgeMetadataRoute(w, r) {
		return
	}
	if b.handleBridgePreAuthPolicy(w, r) {
		return
	}
	if b.handleBridgeAuthentication(w, r) {
		return
	}
	w, r, finishAudit := b.beginAdminAudit(w, r)
	defer finishAudit()

	if b.handleImmediateBridgeRoute(w, r) {
		return
	}
	release, ok := b.acquireBridgeRouteSlot(w, r)
	if !ok {
		return
	}
	defer release()
	if b.handleSpecialBridgeRoute(w, r) {
		return
	}
	if b.handleExactBridgeRoute(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/webapp/") {
		b.handleWebAppPortProxy(w, r)
		return
	}
	b.dispatchBridgeHTTPRoute(w, r, start)
}

func detectTailscaleIP() string {
	iface, err := net.InterfaceByName("tailscale0")
	if err != nil {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipNet, ok := a.(*net.IPNet); ok {
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return ""
}

// procMeminfoPath is read for the memory figures; a variable so tests can
// point it at a fake file.
var procMeminfoPath = "/proc/meminfo"

// readFreeRAMKB returns the RAM that can still be had, in kB: MemAvailable,
// or MemFree+Buffers+Cached on a kernel that has no MemAvailable. MemFree
// alone is not it: the kernel keeps free RAM as page cache, which it gives
// back on demand. 0 means the figures could not be read.
func readFreeRAMKB() int64 {
	raw, err := os.ReadFile(procMeminfoPath)
	if err != nil {
		return 0
	}
	kb := parseMeminfoKB(raw)
	if available, ok := kb["MemAvailable"]; ok {
		return int64(available)
	}
	return int64(kb["MemFree"] + kb["Buffers"] + kb["Cached"])
}

func lastErrorLogLine() string {
	recs := globalLogBuf.SnapshotRecords()
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Level == "error" {
			return recs[i].Line
		}
	}
	return ""
}

func (b *Bridge) handleHealth(w http.ResponseWriter, r *http.Request) {
	// /health is unauthenticated: it only reports the state the monitor loop
	// last recorded. It must not probe the device or start discovery, which
	// would let any caller trigger network activity and skew failover counters.
	b.state.mu.RLock()
	active := b.state.activeTransport
	usbOK := b.state.usbReachable
	wifiOK := b.state.wifiReachable
	wd := b.state.watchdog
	devs := b.state.devices
	npuBusy := b.state.npuBusy
	devIP, wifiIP := b.cfg.DeviceIP, b.cfg.WifiIP
	b.state.mu.RUnlock()

	b.owuiMu.Lock()
	owuiUp := time.Now().Before(b.owuiKnownUp)
	owuiAuthOK := b.owuiAuthOK
	owuiLockdownOK := b.owuiLockdownOK
	b.owuiMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"repo_url":           projectRepoURL,
		"clock_sane":         isClockSane(),
		"openwebui_up":       owuiUp,
		"openwebui_auth_ok":  owuiAuthOK,
		"openwebui_locked":   owuiLockdownOK,
		"free_ram_kb":        readFreeRAMKB(),
		"last_error":         lastErrorLogLine(),
		"npu_busy":           npuBusy,
		"idle_unload_min":    b.cfg.IdleUnloadMinutes,
		"local_domain":       b.cfg.LocalDomain,
		"offline_mode":       b.cfg.OfflineMode,
		"lan_passthrough":    b.cfg.LanPassthrough,
		"tiinyos_compat":     b.cfg.TiinyOSCompat,
		"tiiny_token_loaded": b.auth.Get() != "",
		"active_transport":   active,
		"usb_ip":             devIP,
		"usb_reachable":      usbOK,
		"wifi_ip":            wifiIP,
		"wifi_reachable":     wifiOK,
		"devices":            devs,
		"tailscale_ip":       detectTailscaleIP(),
		"tailscale_only":     b.cfg.TailscaleOnly,
		"web_tools":          b.cfg.WebTools && !b.cfg.OfflineMode,
		"max_output_tokens":  b.cfg.MaxOutputTokens,
		"max_context_chars":  b.cfg.MaxContextChars,
		"default_model":      b.cfg.DefaultModel,
		"vision_model":       b.cfg.VisionModel,
		"model_map":          b.cfg.ModelMap,
		"pin_force_reload":   b.cfg.PinForceReload,
		"telegram_enabled":   b.cfg.TGToken != "",
		"telegram_mode":      b.cfg.TGMode,
		"tls_enabled":        b.cfg.TLSAuto || (b.cfg.TLSCert != "" && b.cfg.TLSKey != ""),
		"dyndns":             getDynDNSStatus(),
		"openai_upstream":    b.cfg.OpenAIUpstream,
		"responses_mode":     b.cfg.ResponsesMode,
		"watchdog":           wd,
		"components":         b.componentHealthSnapshot(),
	})
}

func (b *Bridge) callDevice(ctx context.Context, base *url.URL, method, path, hostHeader string, body []byte) (int, []byte, error) {
	return b.callDeviceQuery(ctx, base, method, path, "", hostHeader, body)
}

func (b *Bridge) callDeviceQuery(ctx context.Context, base *url.URL, method, path, rawQuery, hostHeader string, body []byte) (int, []byte, error) {
	return b.callDeviceQueryLimited(ctx, base, method, path, rawQuery, hostHeader, body, defaultDeviceResponseBytes)
}

// Device control-plane replies are small JSON documents. Without a cap a
// misbehaving (or impersonated) device could fill the router's memory, and
// without a deadline a reply that stalls after its headers would block the
// monitor loop forever, because that loop runs on a context that never ends.
const defaultDeviceResponseBytes = 4 * 1024 * 1024

var deviceCallTimeout = 5 * time.Minute

func (b *Bridge) callDeviceQueryLimited(ctx context.Context, base *url.URL, method, path, rawQuery, hostHeader string, body []byte, maxResponseBytes int64) (int, []byte, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, deviceCallTimeout)
		defer cancel()
	}
	targetURL := joinUpstreamURL(base, path, rawQuery)
	var staleToken string
	authRefreshed := false
	for {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
		if err != nil {
			return 0, nil, err
		}
		if hostHeader != "" {
			req.Host = hostHeader
		} else {
			req.Host = base.Host
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		staleToken = b.auth.Get()
		if staleToken != "" {
			req.Header.Set("Authorization", "Bearer "+staleToken)
		}
		resp, err := b.httpClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized &&
			!authRefreshed &&
			hostHeader != tiinyAuthHost { // its callers sign in themselves, with a limit
			refreshed, refreshErr := b.refreshTiinyAuth(ctx, staleToken)
			if refreshErr != nil {
				_ = resp.Body.Close()
				return http.StatusUnauthorized, nil, refreshErr
			}
			if refreshed {
				_ = resp.Body.Close()
				authRefreshed = true
				continue
			}
		}
		var raw []byte
		var readErr error
		if maxResponseBytes > 0 {
			raw, readErr = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
			if readErr == nil && int64(len(raw)) > maxResponseBytes {
				readErr = fmt.Errorf("response exceeded %d bytes", maxResponseBytes)
				raw = nil
			}
		} else {
			raw, readErr = io.ReadAll(resp.Body)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, raw, readErr
	}
}

func (b *Bridge) effectiveTarget(logicalBase *url.URL, reqPath string, rawQuery string) (string, string) {
	if active := b.activeDeviceURL(); active != nil {
		return joinUpstreamURL(active, reqPath, rawQuery), logicalBase.Host
	}
	return joinUpstreamURL(logicalBase, reqPath, rawQuery), logicalBase.Host
}

func (b *Bridge) proxyOpenAI(w http.ResponseWriter, r *http.Request, start time.Time) {
	if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
		b.handleUnifiedModels(w, r)
		return
	}
	if r.URL.Path == "/v1/rerank" {
		b.handleRerank(w, r)
		return
	}
	if r.URL.Path == "/v1/fim/completions" {
		b.handleFIMCompletions(w, r)
		return
	}
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, r.URL.Path, r.URL.RawQuery)
	b.doProxy(w, r, hostHeader, targetURL, r.URL.Path == "/v1/models", start)
}

func (b *Bridge) proxyWithHost(w http.ResponseWriter, r *http.Request, base *url.URL, hostHeader string, path string, start time.Time) {
	targetURL, effHost := b.effectiveTarget(base, path, r.URL.RawQuery)
	if hostHeader != "" {
		effHost = hostHeader
	}
	b.doProxy(w, r, effHost, targetURL, false, start)
}

func (b *Bridge) proxyDevice(w http.ResponseWriter, r *http.Request, hostHeader string, path string, start time.Time) {
	active := b.activeDeviceURL()
	if active == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{
				"message": "Control plane requires --device-ip or --wifi-ip to be set on the bridge",
				"type":    "invalid_request_error",
				"code":    "device_ip_not_configured",
			},
		})
		return
	}
	targetURL := joinUpstreamURL(active, path, r.URL.RawQuery)
	if hostHeader == "" {
		hostHeader = active.Host
	}
	b.doProxy(w, r, hostHeader, targetURL, false, start)
}

func (b *Bridge) proxyDeviceDiscovery(w http.ResponseWriter, r *http.Request, start time.Time) {
	active := b.activeDeviceURL()
	if active == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{
				"message": "Discovery requires --device-ip or --wifi-ip",
				"type":    "invalid_request_error",
				"code":    "device_ip_not_configured",
			},
		})
		return
	}
	targetURL := fmt.Sprintf("http://%s:39218/device.json", active.Hostname())
	b.doProxy(w, r, active.Hostname()+":39218", targetURL, false, start)
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 2 * time.Second
	}
	var sec int
	if _, err := fmt.Sscanf(val, "%d", &sec); err == nil && sec > 0 {
		if sec > 15 {
			sec = 15
		}
		return time.Duration(sec) * time.Second
	}
	return 2 * time.Second
}

func isGuardrailPath(path string) bool {
	return strings.Contains(path, "chat/completions") ||
		strings.Contains(path, "/responses") ||
		strings.Contains(path, "/messages") ||
		strings.Contains(path, "/api/chat") ||
		strings.Contains(path, "/api/generate")
}

// prepareInferenceMapWithWriter rewrites the request for the local model and,
// when autoload is set (the request goes to the Tiiny model server), makes
// sure that model runs. ok is false when an error reply was written because
// the model cannot be started.
func (b *Bridge) prepareInferenceMapWithWriter(w http.ResponseWriter, r *http.Request, reqMap map[string]any, autoload bool) (changed, ok bool) {
	if model, _ := reqMap["model"].(string); model != "" {
		if aliased, ok := b.routes.ResolveAlias(b.clientTokenName(r), model); ok {
			reqMap["model"] = aliased
			changed = true
		}
	}
	if b.cfg.HelperModel != "" {
		curM, _ := reqMap["model"].(string)
		if strings.EqualFold(r.Header.Get("X-Tiiny-Helper"), "true") || strings.EqualFold(curM, "helper") || strings.EqualFold(curM, "fast") {
			reqMap["model"] = b.cfg.HelperModel
			changed = true
		}
	}
	if rewriteModelInMap(reqMap, b.cfg.ModelMap, b.cfg.DefaultModel) {
		changed = true
	}
	// The Vault context goes in before the context guardrail, so that the
	// trim counts it (fitVaultRAGContext leaves it room).
	if b.injectVaultRAGIfRequested(r, reqMap) {
		changed = true
	}
	if (b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0) && isGuardrailPath(r.URL.Path) {
		if b.applyRequestGuardrails(r.Context(), reqMap) {
			changed = true
		}
	}
	if b.applyComputePlan(r, reqMap) {
		changed = true
	}
	if sm := b.resolveSmartModel(w, r, reqMap); sm != "" && sm != reqMap["model"] {
		reqMap["model"] = sm
		changed = true
	}
	if m, _ := reqMap["model"].(string); strings.TrimSpace(m) != "" {
		trimmed := strings.TrimSpace(m)
		if strings.Contains(r.URL.Path, "audio/speech") && isBaseTTSModel(trimmed) {
			if _, hasVoice := reqMap["voice"]; hasVoice {
				delete(reqMap, "voice")
				changed = true
			}
		}
		if autoload && !strings.HasPrefix(trimmed, "hf.co/") {
			if err := b.ensureModelRunning(r.Context(), trimmed); err != nil {
				writeModelStartError(w, err)
				return changed, false
			}
		}
	}
	return changed, true
}

type inferencePrefixRoute struct {
	prefix   string
	authKind string
	path     string
}

var inferencePrefixRoutes = []inferencePrefixRoute{
	{prefix: "hf.co/", authKind: "openwebui", path: "/ollama/v1/chat/completions"},
}

func isBaseTTSModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return lower == "qwen3-tts-base" || strings.HasSuffix(lower, "-base") || strings.HasSuffix(lower, "_base")
}

// longRunningRouteLimits lists the admin routes whose requests stay open for
// minutes, with how many of each may run at once. They are kept out of the
// short admin queue, and each has its own limit: sharing one slot let an
// open log viewer refuse every model pull. Only exact /router/ paths belong
// here, so no other request can ever take one of these slots.
var longRunningRouteLimits = map[string]int{
	"/router/hf/ollama/pull":   1,
	"/router/hf/ollama/load":   1,
	"/router/logs/stream":      3,
	"/router/hf/import/events": 2,
}

func newLongRunningSlots() map[string]chan struct{} {
	slots := make(map[string]chan struct{}, len(longRunningRouteLimits))
	for path, limit := range longRunningRouteLimits {
		slots[path] = make(chan struct{}, limit)
	}
	return slots
}

func isLongRunningAdminRoute(path string) bool {
	_, ok := longRunningRouteLimits[path]
	return ok
}

// acquireLongRunningSlot waits briefly for a free slot of path. The returned
// function gives the slot back; it is nil when none became free.
func (b *Bridge) acquireLongRunningSlot(ctx context.Context, path string) func() {
	slot := b.longSlots[path]
	if slot == nil {
		return func() {}
	}
	select {
	case slot <- struct{}{}:
		return func() { <-slot }
	case <-ctx.Done():
		return nil
	case <-time.After(10 * time.Second):
		return nil
	}
}

func (b *Bridge) ollamaPort() string {
	if strings.TrimSpace(b.cfg.OllamaPort) != "" {
		return strings.TrimSpace(b.cfg.OllamaPort)
	}
	return openWebUIPort
}

func (b *Bridge) resolveInferenceTarget(model, reqPath string) (targetURL, hostHeader, authKind string) {
	trimmed := strings.TrimSpace(model)
	routes := append([]inferencePrefixRoute(nil), inferencePrefixRoutes...)
	sort.SliceStable(routes, func(i, j int) bool {
		return len(routes[i].prefix) > len(routes[j].prefix)
	})
	for _, route := range routes {
		path := inferenceRoutePath(route, reqPath)
		if strings.HasPrefix(trimmed, route.prefix) && path != "" {
			if base := b.activeDeviceURL(); base != nil {
				hostPort := net.JoinHostPort(base.Hostname(), b.ollamaPort())
				return "http://" + hostPort + path, hostPort, route.authKind
			}
		}
	}
	return "", "", "tiiny"
}

// applyTargetAuth signs dst for its upstream. hf.co/ models (authKind
// "openwebui") get only the OpenWebUI session token: the device token must
// never reach OpenWebUI, so a failed sign-in returns an *openWebUIAuthError
// and leaves dst unsigned. A caller that ignores the error still sends no
// device token; OpenWebUI then refuses the request itself.
func (b *Bridge) applyTargetAuth(dst *http.Request, src *http.Request, authKind string) error {
	if authKind == "openwebui" {
		return b.applyOpenWebUIAuth(dst)
	}
	b.applyUpstreamAuth(dst, src)
	return nil
}

// peekMultipartModel reads at most 4 KB of a multipart/form-data body to extract the "model" field
// without buffering large audio uploads in RAM, then restores r.Body via io.MultiReader.
func peekMultipartModel(r *http.Request) string {
	head, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), r.Body))
	if err != nil || len(head) == 0 {
		return ""
	}
	s := string(head)
	idx := strings.Index(s, `name="model"`)
	if idx < 0 {
		return ""
	}
	rest := s[idx:]
	sep := "\r\n\r\n"
	pos := strings.Index(rest, sep)
	if pos < 0 {
		sep = "\n\n"
		pos = strings.Index(rest, sep)
	}
	if pos < 0 {
		return ""
	}
	val := rest[pos+len(sep):]
	if end := strings.IndexAny(val, "\r\n"); end >= 0 {
		val = val[:end]
	}
	return strings.TrimSpace(val)
}

// persistentTLSCertPaths says where --tls-auto keeps its certificate and key.
// A user service cannot write /etc; its TIINY_STATE_DIR is private, /tmp is not.
func persistentTLSCertPaths() (string, string) {
	if stateDir := strings.TrimSpace(os.Getenv("TIINY_STATE_DIR")); stateDir != "" {
		return filepath.Join(stateDir, "cert.pem"), filepath.Join(stateDir, "key.pem")
	}
	const dir = "/etc/tiiny-bridge"
	if err := os.MkdirAll(dir, 0700); err == nil {
		return dir + "/cert.pem", dir + "/key.pem"
	}
	return "/tmp/tiiny-bridge-cert.pem", "/tmp/tiiny-bridge-key.pem"
}

func isInferencePath(path string) bool {
	for _, s := range []string{"chat/completions", "/responses", "images/generations", "videos/generations", "audio/speech", "audio/transcriptions", "audio/translations", "embeddings", "/messages", "/api/chat", "/api/generate"} {
		if strings.Contains(path, s) {
			return true
		}
	}
	return false
}

func (b *Bridge) doProxy(w http.ResponseWriter, r *http.Request, hostHeader string, targetURL string, isModels bool, start time.Time) {
	if b.proxyWebSocketUpgrade(w, r, targetURL, hostHeader) {
		return
	}
	release, ok := b.acquireProxyInferenceSlot(w, r, start)
	if !ok {
		return
	}
	defer release()
	b.runProxyPipeline(w, r, newProxyPipeline(r, targetURL, hostHeader, isModels), start)
}

// handleResponsesViaChat serves POST /v1/responses by translating it to a
// chat-completions call on the local upstream and translating the reply back.
// Its steps live in responses_via_chat.go.
func (b *Bridge) handleResponsesViaChat(w http.ResponseWriter, r *http.Request, start time.Time) {
	// Translate mode always ends at the local model, so the request waits for
	// the inference slot before its body is read, as doProxy does: requests
	// queued behind a running one hold no body in memory.
	release, ok := b.acquireInferenceSlot(r.Context())
	if !ok {
		writeProxyNormalizedError(w, http.StatusServiceUnavailable, `{"error":"request_cancelled","message":"Request cancelled while waiting in NPU queue"}`)
		return
	}
	defer release()
	reqMap, ok := readResponsesRequest(w, r, b.maxJSONValues())
	if !ok {
		return
	}
	b.ensureAuthFromRequest(r.Context(), r)

	call, ok := b.newResponsesChatCall(w, r, reqMap)
	if !ok {
		return
	}
	resp, ok := b.sendResponsesChatCall(w, r, call, start)
	if !ok {
		return
	}
	defer resp.Body.Close()
	if b.writeHFUpstreamError(w, resp, call.authKind, call.model()) {
		return
	}
	if resp.StatusCode == http.StatusBadGateway && b.writeLockedDiskError(w) {
		return
	}
	if resp.StatusCode >= 400 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, maxProxyErrorResponseBytes))
		writeProxyNormalizedError(w, resp.StatusCode, string(rawErr))
		return
	}

	if stream, _ := call.chatReq["stream"].(bool); !stream {
		b.writeResponsesJSONReply(w, r, resp, call, start)
		return
	}
	b.streamResponsesReply(w, r, resp, call, start)
}

// responsesToChatRequest translates a Responses API request into a
// chat-completions request; its parts live in responses_via_chat.go.
func responsesToChatRequest(req map[string]any) map[string]any {
	stream, _ := req["stream"].(bool)
	out := map[string]any{
		"model":    req["model"],
		"messages": responsesInputMessages(req),
		"stream":   stream,
	}
	copyResponsesPassthroughFields(req, out)
	applyResponsesTools(req, out)
	if format := responsesChatResponseFormat(req); format != nil {
		out["response_format"] = format
	}
	return out
}

// chatToResponsesResponse translates a chat-completions reply into a
// Responses API response; its parts live in responses_via_chat.go.
func chatToResponsesResponse(chatResp map[string]any, fallbackModel string) map[string]any {
	msg := chatResponseMessage(chatResp)
	text, _ := msg["content"].(string)
	output := []any{} // never nil: clients iterate over it
	if text != "" {
		output = append(output, responsesOutputMessage(randID("msg"), "completed", []any{responsesOutputText(text)}))
	}
	output = append(output, responsesOutputToolCalls(msg)...)

	model, _ := chatResp["model"].(string)
	if model == "" {
		model = fallbackModel
	}
	usage, _ := chatResp["usage"].(map[string]any)
	response := map[string]any{
		"id":          randID("resp"),
		"object":      "response",
		"created_at":  time.Now().Unix(),
		"status":      "completed",
		"model":       model,
		"output":      output,
		"output_text": text,
		"usage": map[string]any{
			"input_tokens":  usage["prompt_tokens"],
			"output_tokens": usage["completion_tokens"],
			"total_tokens":  usage["total_tokens"],
		},
	}
	if chatReplyTruncated(chatResp) {
		markResponseIncomplete(response)
	}
	return response
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func isClockSane() bool {
	return clockSaneAt(time.Now())
}

// clockDriftLimit is how far the system clock may be from the Tiiny's Date
// header before the bridge sets it. The router has no battery clock and, on a
// LAN without internet, no working NTP: after a reboot it restarts from the
// time of its last saved file, which is sane but can be hours behind.
const clockDriftLimit = 2 * time.Minute

// clockNeedsSet reports whether a clock reading now must be set to the
// device time: when it is not sane at all, or off by more than the limit.
func clockNeedsSet(now, device time.Time) bool {
	if device.Year() < 2025 {
		return false
	}
	if !clockSaneAt(now) {
		return true
	}
	drift := now.Sub(device)
	return drift > clockDriftLimit || drift < -clockDriftLimit
}

// syncClockFromDevice sets the system clock from the Tiiny's Date header when
// the clock is not sane, or (with checkDrift) when it is off by more than
// clockDriftLimit.
func (b *Bridge) syncClockFromDevice(ctx context.Context) {
	b.syncClockFromDeviceMode(ctx, false)
}

func (b *Bridge) syncClockFromDeviceMode(ctx context.Context, checkDrift bool) {
	if isClockSane() && !checkDrift {
		return
	}
	base := b.activeDeviceURL()
	if base == nil {
		return
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, joinUpstreamURL(base, "/api/v1/sys/status", ""), nil)
	if err != nil {
		return
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
	if dateHdr := resp.Header.Get("Date"); dateHdr != "" {
		if t, pErr := http.ParseTime(dateHdr); pErr == nil && clockNeedsSet(time.Now(), t) {
			tv := syscall.NsecToTimeval(t.UnixNano())
			if err := syscall.Settimeofday(&tv); err != nil {
				log.Printf("[clock] could not set the system clock from the Tiiny Date header: %v", err)
				return
			}
			log.Printf("[clock] synced system clock from Tiiny Date header: %s", t.UTC().Format(time.RFC3339))
			b.noteClockSynced(ctx)
		}
	}
}

func (b *Bridge) waitForDeviceBoot(ctx context.Context) {
	if b.deviceURL == nil && b.wifiURL == nil {
		return
	}
	for _, wait := range []time.Duration{0, 2 * time.Second, 4 * time.Second, 8 * time.Second} {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		b.refreshTransport(ctx)
		b.state.mu.RLock()
		ok := b.state.usbReachable || b.state.wifiReachable
		b.state.mu.RUnlock()
		if ok {
			return
		}
		log.Println("[boot] waiting for Tiiny USB/Wi-Fi link...")
	}
}

func main() {
	var cfg Config
	var timeoutSec int
	var hfTimeoutSec int
	var pinIntervalSec int

	flag.StringVar(&cfg.ListenAddr, "listen", envOr("BRIDGE_LISTEN", "127.0.0.1:11435"), "Listen address (use 0.0.0.0:11435 on router)")
	flag.StringVar(&cfg.LocalDomain, "local-domain", envOr("BRIDGE_LOCAL_DOMAIN", "tiiny-bridge.local"), "Local mDNS/LAN domain name advertised in /health")
	flag.StringVar(&cfg.Lang, "lang", envOr("TIINY_LANG", "en"), "Default UI language for the WebUI and Telegram replies (a tag from go-bridge/locales, e.g. en or hu)")
	flag.BoolVar(&cfg.OfflineMode, "offline", os.Getenv("BRIDGE_OFFLINE") == "true", "Direct PC-to-Router offline LAN mode (disables outbound Telegram polling and web tools)")
	flag.BoolVar(&cfg.LanPassthrough, "lan-passthrough", os.Getenv("BRIDGE_LAN_PASSTHROUGH") == "true", "Transparent L7 passthrough on :11435 (skips JSON rewriting/normalization)")
	flag.BoolVar(&cfg.TailscaleOnly, "tailscale-only", os.Getenv("BRIDGE_TAILSCALE_ONLY") == "true", "Bind only to tailscale0 IPv4 address (port from --listen)")
	flag.StringVar(&cfg.DeviceIP, "device-ip", os.Getenv("TIINY_DEVICE_IP"), "Tiiny USB IP (primary link)")
	flag.StringVar(&cfg.WifiIP, "wifi-ip", os.Getenv("TIINY_WIFI_IP"), "Tiiny Wi-Fi IP (secondary/failover or Wi-Fi-only link)")
	flag.StringVar(&cfg.OpenAIUpstream, "openai-upstream", envOr("TIINY_OPENAI_UPSTREAM", "http://openai.api.tiiny/v1"), "Tiiny OpenAI upstream URL")
	flag.StringVar(&cfg.AnthropicUp, "anthropic-upstream", envOr("TIINY_ANTHROPIC_UPSTREAM", "http://anthropic.api.tiiny"), "Tiiny Anthropic upstream URL")
	flag.StringVar(&cfg.OllamaUp, "ollama-upstream", envOr("TIINY_OLLAMA_UPSTREAM", "http://ollama.api.tiiny"), "Tiiny Ollama upstream URL")
	flag.StringVar(&cfg.CloudOpenAIUpstream, "cloud-openai-upstream", envOr("TIINY_CLOUD_OPENAI_UPSTREAM", "https://api.openai.com"), "Cloud OpenAI-compatible API base URL")
	flag.StringVar(&cfg.CloudAnthropicUpstream, "cloud-anthropic-upstream", envOr("TIINY_CLOUD_ANTHROPIC_UPSTREAM", "https://api.anthropic.com"), "Cloud Anthropic API base URL")
	flag.StringVar(&cfg.CloudOpenAIAPIKey, "cloud-openai-api-key", os.Getenv("CLOUD_OPENAI_API_KEY"), "Cloud OpenAI API key from bridge secrets")
	flag.StringVar(&cfg.CloudAnthropicAPIKey, "cloud-anthropic-api-key", os.Getenv("CLOUD_ANTHROPIC_API_KEY"), "Cloud Anthropic API key from bridge secrets")
	flag.StringVar(&cfg.OllamaPort, "ollama-port", envOr("TIINY_OLLAMA_PORT", "9891"), "OpenWebUI Ollama port on Tiiny device")
	flag.IntVar(&cfg.OllamaMaxModelGB, "ollama-max-model-gb", 30, "Max Ollama GGUF model size in GB before preflight rejects")
	flag.StringVar(&cfg.OpenWebUIEmail, "openwebui-email", os.Getenv("OPENWEBUI_EMAIL"), "Rotated OpenWebUI account email (store in /etc/tiiny-bridge/secrets.env)")
	flag.StringVar(&cfg.OpenWebUIPassword, "openwebui-password", os.Getenv("OPENWEBUI_PASSWORD"), "Rotated OpenWebUI account password (store in /etc/tiiny-bridge/secrets.env)")
	flag.StringVar(&cfg.OpenWebUIBootstrapEmail, "openwebui-bootstrap-email", os.Getenv("OPENWEBUI_BOOTSTRAP_EMAIL"), "One-time OpenWebUI bootstrap email for automatic credential rotation")
	flag.StringVar(&cfg.OpenWebUIBootstrapPassword, "openwebui-bootstrap-password", os.Getenv("OPENWEBUI_BOOTSTRAP_PASSWORD"), "One-time OpenWebUI bootstrap password for automatic credential rotation")
	flag.BoolVar(&cfg.AllowPrivateURLs, "allow-private-urls", false, "Allow private/LAN URLs in pull-url (disabled by default for SSRF protection)")
	flag.StringVar(&cfg.ComputePlan, "compute-plan", os.Getenv("TIINY_COMPUTE_PLAN"), "Dual compute pool config (e.g. npu=Qwen/Qwen3-Coder-Next,cpu=hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M)")
	flag.StringVar(&cfg.TiinyAPIKey, "tiiny-key", os.Getenv("TIINY_API_KEY"), "Tiiny API key (optional fallback/injection)")
	flag.StringVar(&cfg.TiinyPassword, "tiiny-password", os.Getenv("TIINY_PASSWORD"), "Optional Tiiny device password for automatic login/token fetch at startup")
	flag.StringVar(&cfg.BridgeToken, "bridge-token", os.Getenv("BRIDGE_AUTH_TOKEN"), "Optional bearer token required from remote clients")
	flag.StringVar(&cfg.ClientTokens, "client-tokens", os.Getenv("BRIDGE_CLIENT_TOKENS"), "Optional scoped client tokens (e.g. codex=tok1,claude=tok2)")
	flag.StringVar(&cfg.KioskToken, "kiosk-token", os.Getenv("BRIDGE_KIOSK_TOKEN"), "Optional read-only WebUI token for kiosk displays")
	flag.StringVar(&cfg.ResponsesMode, "responses-mode", envOr("TIINY_RESPONSES_MODE", "translate"), "translate | passthrough")
	flag.StringVar(&cfg.PinnedModel, "pinned-model", os.Getenv("TIINY_PINNED_MODEL"), "Model ID to keep pinned/running on Tiiny")
	flag.IntVar(&pinIntervalSec, "pin-interval", 30, "Model watchdog check interval in seconds")
	flag.BoolVar(&cfg.PinForceReload, "pin-force-reload", os.Getenv("TIINY_PIN_FORCE_RELOAD") == "true", "If start fails, call unload_all then start again")
	flag.BoolVar(&cfg.WebTools, "web-tools", os.Getenv("TIINY_WEB_TOOLS") == "true", "Inject web_search/web_fetch tools for non-streaming chat without client tools")
	flag.BoolVar(&cfg.AuditPersist, "audit-persist", auditPersistFromEnv(), "Save admin audit records to /etc/tiiny-bridge/state/audit.jsonl (at most 32 KiB, 30 writes an hour; env TIINY_AUDIT_PERSIST=1)")
	flag.BoolVar(&cfg.AgentScheduler, "agent-scheduler", os.Getenv("TIINY_AGENT_SCHEDULER") == "true", "Run agent schedule:* and event:* triggers (a scheduled run takes the inference slot)")
	flag.StringVar(&cfg.ScheduleUTCOffset, "schedule-utc-offset", envOr("TIINY_SCHEDULE_UTC_OFFSET", "+00:00"), "Fixed UTC offset for agent schedule times, e.g. +01:00 or -05:30 (no time zone data on the router)")
	registerGuardrailFlags(flag.CommandLine, &cfg)
	registerBodyLimitFlag(flag.CommandLine, &cfg)
	registerExtMCPFlag(flag.CommandLine, &cfg)
	flag.StringVar(&cfg.ModelMap, "model-map", os.Getenv("TIINY_MODEL_MAP"), "Comma-separated model rewrites (e.g. deepseek-chat=Qwen/Qwen3-Coder-Next,*=Qwen/Qwen3-Coder-Next)")
	flag.StringVar(&cfg.DefaultModel, "default-model", os.Getenv("TIINY_DEFAULT_MODEL"), "Fallback model ID when request model is empty")
	flag.StringVar(&cfg.HelperModel, "helper-model", os.Getenv("TIINY_HELPER_MODEL"), "Optional fast helper model ID when X-Tiiny-Helper: true or model=helper/fast")
	flag.StringVar(&cfg.VisionModel, "vision-model", os.Getenv("TIINY_VISION_MODEL"), "Optional model ID for tiiny-auto vision/image requests (falls back to --default-model)")
	flag.StringVar(&cfg.FallbackChain, "fallback-chain", os.Getenv("TIINY_FALLBACK_CHAIN"), "Optional fallback model chain, e.g. model-a>model-b")
	flag.BoolVar(&cfg.MockModel, "mock-model", os.Getenv("TIINY_MOCK_MODEL") == "true", "Enable deterministic tiiny-mock inference for offline CI and app tests")
	flag.IntVar(&timeoutSec, "timeout", 240, "Upstream response header timeout in seconds")
	flag.IntVar(&hfTimeoutSec, "hf-timeout", envIntOr("TIINY_HF_TIMEOUT", 900), "Response header timeout in seconds for hf.co/ models served by the Tiiny's OpenWebUI/Ollama (CPU model loading is slow)")
	flag.StringVar(&cfg.HFMakeRoom, "hf-make-room", envOr("TIINY_HF_MAKE_ROOM", "ollama"), "When an hf.co/ model does not fit in the Tiiny's RAM, free memory and retry once: off, ollama (unload other Ollama models) or all (also stop NPU models and other web apps)")
	flag.StringVar(&cfg.TLSCert, "tls-cert", os.Getenv("BRIDGE_TLS_CERT"), "Optional TLS cert file")
	flag.StringVar(&cfg.TLSKey, "tls-key", os.Getenv("BRIDGE_TLS_KEY"), "Optional TLS key file")
	flag.BoolVar(&cfg.TLSAuto, "tls-auto", os.Getenv("BRIDGE_TLS_AUTO") == "true", "Auto-generate self-signed ECDSA TLS certificate for HTTPS proxy")
	flag.StringVar(&cfg.DynDNSProvider, "dyndns-provider", os.Getenv("DYNDNS_PROVIDER"), "Optional DynDNS provider: duckdns | dynv6")
	flag.StringVar(&cfg.DynDNSDomain, "dyndns-domain", os.Getenv("DYNDNS_DOMAIN"), "DynDNS domain/hostname")
	flag.StringVar(&cfg.DynDNSToken, "dyndns-token", os.Getenv("DYNDNS_TOKEN"), "DynDNS update token")
	dyndnsIntervalMin := 5
	flag.IntVar(&dyndnsIntervalMin, "dyndns-interval", 5, "DynDNS update interval in minutes")
	idleEnv := 15
	if v := strings.TrimSpace(os.Getenv("TIINY_IDLE_UNLOAD_MINUTES")); v != "" {
		_, _ = fmt.Sscanf(v, "%d", &idleEnv)
	}
	flag.IntVar(&cfg.IdleUnloadMinutes, "idle-unload-minutes", idleEnv, "Auto-unload idle NPU models after N minutes to quiet Tiiny fan (0 = disabled)")
	flag.StringVar(&cfg.TGToken, "tg-token", os.Getenv("TELEGRAM_BOT_TOKEN"), "Optional Telegram Bot API token")
	flag.StringVar(&cfg.TGAllowedUsers, "tg-allowed-users", os.Getenv("TELEGRAM_ALLOWED_USERS"), "Comma-separated allowed Telegram numeric user IDs")
	flag.StringVar(&cfg.TGAdminUsers, "tg-admin-users", os.Getenv("TELEGRAM_ADMIN_USERS"), "Comma-separated Telegram user IDs that may run admin commands (default: every allowed user)")
	flag.StringVar(&cfg.TGModel, "tg-model", os.Getenv("TELEGRAM_MODEL"), "Default model ID for Telegram chat (auto-detected if empty)")
	flag.StringVar(&cfg.TGMode, "tg-mode", envOr("TELEGRAM_MODE", "polling"), "Telegram update mode: polling | webhook")
	flag.StringVar(&cfg.TGWebhookSecret, "tg-webhook-secret", os.Getenv("TELEGRAM_WEBHOOK_SECRET"), "Secret token for X-Telegram-Bot-Api-Secret-Token verification in webhook mode")
	flag.BoolVar(&cfg.TiinyOSCompat, "tiinyos-compat", os.Getenv("TIINYOS_COMPAT") == "true", "Enable TiinyOS desktop / tiinyos-linux discovery & vhost/WebSocket relay (UDP 39217 + TCP 39218/80/5555)")
	flag.StringVar(&cfg.TiinyOSUDPAddr, "tiinyos-udp-addr", envOr("TIINYOS_UDP_ADDR", "0.0.0.0:39217"), "UDP listen address for TiinyOS discovery relay")
	flag.StringVar(&cfg.TiinyOSDiscoveryAddr, "tiinyos-discovery-addr", envOr("TIINYOS_DISCOVERY_ADDR", "127.0.0.1:39218"), "TCP listen address for TiinyOS /device.json discovery relay")
	flag.StringVar(&cfg.TiinyOSHTTPAddr, "tiinyos-http-addr", envOr("TIINYOS_HTTP_ADDR", "127.0.0.1:80"), "TCP listen address for TiinyOS virtual-host & WebSocket relay")
	flag.StringVar(&cfg.TiinyOSUpgradeAddr, "tiinyos-upgrade-addr", envOr("TIINYOS_UPGRADE_ADDR", "127.0.0.1:5555"), "TCP listen address for TiinyOS firmware upgrade relay")
	flag.BoolVar(&cfg.MCPStdio, "mcp-stdio", false, "Run as an MCP (Model Context Protocol) JSON-RPC 2.0 stdio server")
	flag.StringVar(&cfg.MCPURL, "mcp-url", os.Getenv("TIINY_MCP_URL"), "Optional remote bridge URL when using --mcp-stdio (e.g. http://192.168.1.250:11435)")
	cliMode := false
	cliURL := envOr("TIINY_BRIDGE_URL", "http://127.0.0.1:11435")
	cliTokenEnv := envOr("BRIDGE_AUTH_TOKEN", "")
	cliTokenFlag := ""
	cliTokenFile := ""
	flag.BoolVar(&cliMode, "cli", false, "Run as a remote CLI client against --url")
	flag.StringVar(&cliURL, "url", cliURL, "Target tiiny-bridge URL for --cli")
	flag.StringVar(&cliTokenFlag, "token", "", "Optional bearer token for --cli (prefer BRIDGE_AUTH_TOKEN or --token-file)")
	flag.StringVar(&cliTokenFile, "token-file", "", "Optional file containing bearer token for --cli")
	showVersion := false
	logLevel := envOr("BRIDGE_LOG_LEVEL", "info")
	logLines := 250
	flag.BoolVar(&showVersion, "version", false, "Print version and repository URL, then exit")
	flag.StringVar(&logLevel, "log-level", logLevel, "Log level: debug | info | warn | error")
	flag.IntVar(&logLines, "log-lines", logLines, "Max log lines retained in memory ring buffer")
	flag.BoolVar(&cfg.Debug, "debug", false, "Enable request/latency debug logging")
	origUsage := flag.Usage
	flag.Usage = func() {
		origUsage()
		fmt.Fprintf(os.Stderr, "\nRepository: %s\n", projectRepoURL)
	}
	flag.Parse()
	setGlobalLogLevel(logLevel)
	configureLogBuffer(logLines)
	if showVersion {
		fmt.Printf("tiiny-bridge %s (%s)\n", bridgeVersion, projectRepoURL)
		return
	}

	args := flag.Args()
	if cliMode || (len(args) > 0 && args[0] == "cli") {
		if !cliMode && len(args) > 0 && args[0] == "cli" {
			args = args[1:]
		}
		tok := cliTokenEnv
		if cliTokenFile != "" {
			if b, fErr := os.ReadFile(cliTokenFile); fErr == nil {
				tok = strings.TrimSpace(string(b))
			} else {
				log.Fatalf("failed to read --token-file: %v", fErr)
			}
		} else if cliTokenFlag != "" {
			fmt.Fprintln(os.Stderr, "warning: --token exposes secret in process list; prefer BRIDGE_AUTH_TOKEN or --token-file")
			tok = cliTokenFlag
		}
		os.Exit(runRemoteCLI(cliURL, tok, args))
	}

	log.SetOutput(scrubbingWriter{dst: io.MultiWriter(os.Stderr, globalLogBuf)})
	warnIfAdminRoutesDisabled(cfg)

	cfg.Timeout = time.Duration(timeoutSec) * time.Second
	cfg.HFTimeout = time.Duration(hfTimeoutSec) * time.Second
	cfg.PinInterval = time.Duration(pinIntervalSec) * time.Second
	cfg.DynDNSInterval = time.Duration(dyndnsIntervalMin) * time.Minute
	if cfg.TailscaleOnly {
		tsIP := detectTailscaleIP()
		if tsIP == "" {
			log.Fatalf("--tailscale-only set, but tailscale0 IPv4 address not found")
		}
		_, port, err := net.SplitHostPort(cfg.ListenAddr)
		if err != nil || port == "" {
			port = "11435"
		}
		cfg.ListenAddr = net.JoinHostPort(tsIP, port)
	}
	b, err := newBridge(cfg)
	if err != nil {
		log.Fatalf("init error: %v", err)
	}
	if cfg.MCPStdio {
		runMCPStdio(b, cfg.MCPURL, cfg.BridgeToken)
		return
	}
	b.loadAutomationState()
	b.startExtMCP()

	botCtx, botCancel := context.WithCancel(context.Background())
	defer botCancel()
	b.startHeapRelease(botCtx)
	b.startTokenStatsPersistence(botCtx)
	b.startAuditPersistence(botCtx)
	b.goSafe("boot-init", func() {
		b.waitForDeviceBoot(botCtx)
		if !isClockSane() {
			log.Printf("[clock] WARNING: system clock %s is before 2025; attempting sync from Tiiny", time.Now().UTC().Format(time.RFC3339))
			b.syncClockFromDevice(botCtx)
		} else {
			// A sane clock can still be hours behind after a reboot.
			b.syncClockFromDeviceMode(botCtx, true)
		}
		if cfg.TiinyPassword != "" && b.auth.Get() == "" {
			// The health check may have signed in already; this shares its limits.
			if _, lErr := b.refreshTiinyAuth(botCtx, ""); b.auth.Get() != "" {
				log.Println("[auth] auto-login succeeded; Tiiny token captured in memory")
			} else {
				log.Printf("[auth] auto-login failed (password refused=%v err=%v)", b.savedPasswordWasRefused(), lErr)
			}
		}
	}, GoSafeOptions{Restart: true})
	b.goSafe("monitor-loop", func() {
		b.startMonitorLoop(botCtx)
	}, GoSafeOptions{Restart: true})
	b.goSafe("component-health-loop", func() {
		b.healthRegistry.start(botCtx)
	}, GoSafeOptions{Restart: true})
	if cfg.DynDNSProvider != "" && !cfg.OfflineMode {
		b.goSafe("dyndns-loop", func() {
			for !isClockSane() {
				select {
				case <-botCtx.Done():
					return
				case <-time.After(15 * time.Second):
					b.syncClockFromDevice(botCtx)
				}
			}
			b.startDynDNSLoop(botCtx)
		}, GoSafeOptions{Restart: true})
	}
	if cfg.TGToken != "" && cfg.TGMode != "webhook" && !cfg.OfflineMode {
		b.goSafe("telegram-poll-loop", func() {
			for !isClockSane() {
				select {
				case <-botCtx.Done():
					return
				case <-time.After(10 * time.Second):
					b.syncClockFromDevice(botCtx)
				}
			}
			b.startTelegramBot(botCtx)
		}, GoSafeOptions{Restart: true})
	}
	if cfg.TGToken != "" && !cfg.OfflineMode {
		b.goSafe("telegram-status-loop", func() {
			b.startTelegramStatusLoop(botCtx)
		}, GoSafeOptions{Restart: true})
	}
	var extraSrvs []*http.Server
	if cfg.TiinyOSCompat {
		extraSrvs = b.startTiinyOSCompat(botCtx)
	}

	if err := checkListenAuth(cfg); err != nil {
		log.Fatal(err)
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           b,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	b.goSafe("http-server", func() {
		log.Print(startupListenLine(cfg))
		var serveErr error
		if cfg.TLSAuto && (cfg.TLSCert == "" || cfg.TLSKey == "") {
			cfg.TLSCert, cfg.TLSKey = persistentTLSCertPaths()
			// Checked again once a day by the monitor loop and swapped in
			// without a restart (renewAutoTLSIfDue).
			tlsCfg, cErr := b.startAutoTLS(cfg.TLSCert, cfg.TLSKey)
			if cErr != nil {
				log.Fatalf("tls-auto cert error: %v", cErr)
			}
			srv.TLSConfig = tlsCfg
			log.Printf("[tls] auto-generated self-signed HTTPS cert (%s)", cfg.TLSCert)
		}
		if srv.TLSConfig != nil {
			serveErr = srv.ListenAndServeTLS("", "")
		} else if cfg.TLSCert != "" && cfg.TLSKey != "" {
			serveErr = srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			serveErr = srv.ListenAndServe()
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			log.Fatalf("server error: %v", serveErr)
		}
	})

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	botCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	for _, s := range extraSrvs {
		_ = s.Shutdown(ctx)
	}
	flushAuditOnShutdown()
	b.tokens.SavePersisted("shutdown")
	log.Println("tiiny-bridge stopped.")
}
