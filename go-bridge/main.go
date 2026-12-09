package main

import (
	"bufio"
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
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	ListenAddr                 string
	LocalDomain                string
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
	AllowWANAdmin              bool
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
	MaxOutputTokens            int
	MaxContextChars            int
	ModelMap                   string
	DefaultModel               string
	HelperModel                string
	VisionModel                string
	FallbackChain              string
	MockModel                  bool
	Timeout                    time.Duration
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
	TGModel                    string
	TGMode                     string
	TGWebhookSecret            string
	TiinyOSCompat              bool
	TiinyOSUDPAddr             string
	TiinyOSDiscoveryAddr       string
	TiinyOSHTTPAddr            string
	TiinyOSUpgradeAddr         string
	MCPStdio                   bool
	MCPURL                     string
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
	adminSem         chan struct{}
	pullSem          chan struct{}
	owuiMu           sync.Mutex
	owuiKnownUp      time.Time
	owuiStarting     chan struct{}
	owuiSessionToken string
	owuiAuthOK       bool
	tokens           *TokenStats
	auth             *AuthStore
	routes           *ClientRouteStore
	authFailures     *AuthFailureLimiter
	agents           *AgentStore
	httpClient       *http.Client
	authRefreshMu    sync.Mutex
	lastAuthRefresh  time.Time
	healthRegistry   *HealthRegistry
	circuits         *CircuitBreakers
	localSessions    *LocalSessionStore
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

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: cfg.Timeout, // No total Client.Timeout so SSE streams are never killed mid-flight
	}

	globalClientTokens = cfg.ClientTokens
	bridge := &Bridge{
		cfg:          cfg,
		openaiURL:    ou,
		anthroURL:    au,
		ollamaURL:    olu,
		deviceURL:    du,
		wifiURL:      wu,
		state:        &TransportState{activeTransport: "default"},
		tokens:       &TokenStats{},
		routes:       newClientRouteStore(),
		authFailures: NewAuthFailureLimiter(),
		npuSem:       make(chan struct{}, 1),
		adminSem:     make(chan struct{}, 2),
		pullSem:      make(chan struct{}, 1),
		auth:         newAuthStore(cfg.TiinyAPIKey),
		agents:       newAgentStore(),
		httpClient:   &http.Client{Transport: transport},
	}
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

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 10 {
		return "***"
	}
	return s[:6] + "..." + s[len(s)-4:]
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
	if c := strings.TrimSpace(r.Header.Get("X-Tiiny-Client")); c != "" {
		return strings.ToLower(c)
	}

	if name, ok := bClientTokenFromReq(r); ok {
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

func (b *Bridge) clientTokenName(r *http.Request) string {
	if client, ok := matchClientTokenInList(b.cfg.ClientTokens, extractClientBearerOrKey(r)); ok {
		return client
	}
	if entry, ok := matchEphemeralToken(extractClientBearerOrKey(r)); ok && strings.TrimSpace(entry.Name) != "" {
		return strings.ToLower(strings.TrimSpace(entry.Name))
	}
	if client := strings.TrimSpace(r.Header.Get("X-Tiiny-Client")); client != "" && b.isAdminRequest(r) {
		return strings.ToLower(client)
	}
	identity := requestRemoteIP(r.RemoteAddr) + "\x00" + strings.ToLower(strings.TrimSpace(r.Header.Get("User-Agent")))
	sum := sha256.Sum256([]byte(identity))
	return "anonymous-" + hex.EncodeToString(sum[:6])
}

func (b *Bridge) isAdminRequest(r *http.Request) bool {
	tok := extractClientBearerOrKey(r)
	return b.cfg.BridgeToken != "" &&
		subtle.ConstantTimeCompare([]byte(tok), []byte(b.cfg.BridgeToken)) == 1
}

var globalClientTokens string

func bClientTokenFromReq(r *http.Request) (string, bool) {
	return matchClientTokenInList(globalClientTokens, extractClientBearerOrKey(r))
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
	if b.cfg.BridgeToken == "" && b.cfg.ClientTokens == "" && b.cfg.KioskToken == "" {
		return true
	}
	tok := extractClientBearerOrKey(r)
	if tok == "" {
		return false
	}
	if b.isAdminRequest(r) {
		return true
	}
	if isAdminRoute(r.URL.Path) && b.cfg.BridgeToken != "" {
		return false
	}
	if _, ok := matchClientTokenInList(b.cfg.ClientTokens, tok); ok {
		return true
	}
	_, ok := matchEphemeralToken(tok)
	return ok
}

func isAdminRoute(path string) bool {
	if path == "/router/about" {
		return false
	}
	return strings.HasPrefix(path, "/router/") ||
		strings.HasPrefix(path, "/api/v1/sys/") ||
		strings.Contains(path, "/unload_all")
}

func isLANOrLoopback(remoteAddr string) bool {
	if remoteAddr == "" || remoteAddr == "192.0.2.1:1234" {
		return true
	}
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

func (b *Bridge) applyUpstreamAuth(dst *http.Request, src *http.Request) {
	tiinyTok := b.auth.Get()
	// A captured/configured Tiiny token is authoritative; never forward a client credential as device auth.
	if tiinyTok != "" {
		dst.Header.Set("Authorization", "Bearer "+tiinyTok)
		return
	}
	if auth := src.Header.Get("Authorization"); auth != "" {
		dst.Header.Set("Authorization", auth)
	} else if key := src.Header.Get("x-api-key"); key != "" {
		dst.Header.Set("Authorization", "Bearer "+key)
	} else if tiinyTok != "" {
		dst.Header.Set("Authorization", "Bearer "+tiinyTok)
	}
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

	if r.URL.Path == "/" || r.URL.Path == "/ui" {
		b.handleWebUI(w, r)
		return
	}
	if r.URL.Path == "/manifest.json" {
		b.handlePWAManifest(w, r)
		return
	}
	if r.URL.Path == "/sw.js" {
		b.handlePWAServiceWorker(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/cgi-bin/luci") {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if r.URL.Path == "/health" {
		b.handleHealth(w, r)
		return
	}
	reqID := strings.TrimSpace(r.Header.Get("X-Tiiny-Request-Id"))
	if reqID == "" {
		reqID = strings.TrimSpace(r.Header.Get("X-Request-Id"))
	}
	if reqID == "" {
		reqID = randID("req")
	}
	w.Header().Set("X-Tiiny-Request-Id", reqID)
	if r.URL.Path == "/router/about" {
		b.handleRouterAbout(w, r)
		return
	}
	if r.URL.Path == "/metrics" {
		b.handleMetrics(w, r)
		return
	}
	if r.URL.Path == "/stats" {
		stats := b.tokens.SnapshotWithClients()
		stats["background_panics"] = supervisorPanicSnapshot()
		stats["circuits"] = b.circuits.Snapshot()
		writeJSON(w, http.StatusOK, stats)
		return
	}
	if r.URL.Path == "/telegram/webhook" && r.Method == http.MethodPost {
		b.handleTelegramWebhook(w, r)
		return
	}

	isLargeUpload := strings.HasPrefix(r.URL.Path, "/v1/files") ||
		strings.HasPrefix(r.URL.Path, "/v1/audio/") ||
		strings.HasPrefix(r.URL.Path, "/manage/vault/") ||
		strings.HasPrefix(r.URL.Path, "/router/upload-") ||
		strings.HasPrefix(r.URL.Path, "/router/hf/ollama/upload")
	if r.Body != nil && !isLargeUpload {
		r.Body = http.MaxBytesReader(w, r.Body, 4*1024*1024)
	}
	if !b.cfg.AllowWANAdmin && isAdminRoute(r.URL.Path) && !isLANOrLoopback(r.RemoteAddr) {
		recordAudit(r, "admin_wan_block", "denied", r.RemoteAddr)
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"message": "admin routes are restricted to LAN/RFC1918/VPN clients", "type": "permission_error", "code": "admin_lan_only"}})
		return
	}
	if b.isKioskCredential(r) && !b.kioskRequestAllowed(r) {
		recordAudit(r, "kiosk_write_block", "denied", r.URL.Path)
		writeKioskForbidden(w)
		return
	}
	remoteIP := requestRemoteIP(r.RemoteAddr)
	exemptAuthThrottle := isLoopbackRemote(r.RemoteAddr)
	if !exemptAuthThrottle {
		if delay := b.authFailures.RetryAfter(remoteIP); delay > 0 {
			writeAuthThrottle(w, delay)
			return
		}
	}
	if !b.checkBridgeAuth(r) {
		delay, newlyLocked := time.Duration(0), false
		if !exemptAuthThrottle {
			delay, newlyLocked = b.authFailures.Record(remoteIP)
			if newlyLocked {
				b.alertAuthLockout(r.Context(), remoteIP)
			}
		}
		if delay > 0 {
			writeAuthThrottle(w, delay)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(normalizeErrorBytes(http.StatusUnauthorized, []byte(`{"error":"unauthorized","message":"Invalid or missing bridge token"}`)))
		return
	}
	b.authFailures.Clear(remoteIP)
	if ok, msg := b.checkClientQuota(r); !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"message": msg, "type": "rate_limit_error", "code": "rate_limit_exceeded"}})
		return
	}

	if r.Method == http.MethodPost && r.Header.Get("X-Tiiny-Telegram-Chat-ID") != "" &&
		(r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/v1/responses") {
		b.handleAsyncTelegramInference(w, r, r.URL.Path == "/v1/responses")
		return
	}
	if r.URL.Path == "/mcp" {
		b.handleMCPHTTP(w, r)
		return
	}
	if isLongRunningAdminRoute(r.URL.Path) {
		if !b.acquirePullSlot(r.Context()) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "pull already in progress", "type": "server_error", "code": "pull_busy"}})
			return
		}
		defer b.releasePullSlot()
	} else if strings.HasPrefix(r.URL.Path, "/router/") {
		if !b.acquireAdminSlot(r.Context()) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "router busy", "type": "server_error", "code": "router_busy"}})
			return
		}
		defer b.releaseAdminSlot()
	}
	if r.URL.Path == "/v1/batch" || strings.HasPrefix(r.URL.Path, "/v1/batch/") {
		b.handleBatchAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/router/telegram/approvals") {
		b.handleRouterTelegramApprovals(w, r)
		return
	}
	if b.handleMockInference(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/router/modeltest") {
		b.handleRouterModelTest(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/router/local-session/") {
		b.handleRouterLocalSession(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/router/research") {
		b.handleRouterResearch(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/router/agents") {
		b.handleRouterAgents(w, r)
		return
	}
	if r.URL.Path == "/.well-known/agent.json" {
		b.handleA2AAgentCard(w, r)
		return
	}
	if r.URL.Path == "/a2a/tasks" {
		b.handleA2ATask(w, r)
		return
	}
	switch r.URL.Path {
	case "/router/presets":
		b.handleRouterPresets(w, r)
		return
	case "/router/webhooks":
		b.handleRouterWebhooks(w, r)
		return
	case "/router/pipelines":
		b.handleRouterPipelines(w, r)
		return
	case "/router/info":
		b.handleRouterInfo(w, r)
		return
	case "/router/autostart":
		b.handleRouterAutoStart(w, r)
		return
	case "/router/devices":
		b.handleRouterDevices(w, r)
		return
	case "/router/devices/select":
		b.handleRouterDeviceSelect(w, r)
		return
	case "/router/telegram":
		b.handleRouterTelegram(w, r)
		return
	case "/router/telegram/command":
		b.handleRouterTelegramCommand(w, r)
		return
	case "/router/wifi":
		b.handleRouterWifi(w, r)
		return
	case "/router/transport":
		b.handleRouterTransport(w, r)
		return
	case "/router/logs":
		b.handleRouterLogs(w, r)
		return
	case "/router/logs/level":
		b.handleRouterLogsLevel(w, r)
		return
	case "/router/logs/stream":
		b.handleRouterLogsStream(w, r)
		return
	case "/router/logs/report":
		b.handleRouterLogsReport(w, r)
		return
	case "/router/audit":
		b.handleRouterAudit(w, r)
		return
	case "/router/vpn":
		b.handleRouterVPN(w, r)
		return
	case "/router/selftest":
		b.handleRouterSelfTest(w, r)
		return
	case "/router/dyndns":
		b.handleRouterDynDNS(w, r)
		return
	case "/router/token":
		b.handleRouterToken(w, r)
		return
	case "/router/config/export":
		b.handleRouterConfigExport(w, r)
		return
	case "/router/config/import":
		b.handleRouterConfigImport(w, r)
		return
	case "/router/settings":
		b.handleRouterSettings(w, r)
		return
	case "/router/client-config":
		b.handleRouterClientConfig(w, r)
		return
	case "/router/route/aliases":
		b.handleRouterRouteAliases(w, r)
		return
	case "/router/route":
		b.handleRouterRoute(w, r)
		return
	case "/router/tokens/ephemeral":
		b.handleRouterEphemeralToken(w, r)
		return
	case "/router/time":
		b.handleRouterTime(w, r)
		return
	case "/router/hf/search":
		b.handleRouterHFSearch(w, r)
		return
	case "/router/hf/files":
		b.handleRouterHFFiles(w, r)
		return
	case "/router/hf/import/toolkits":
		b.handleRouterHFImportToolkits(w, r)
		return
	case "/router/hf/import/inspect":
		b.handleRouterHFImportInspect(w, r)
		return
	case "/router/hf/import":
		b.handleRouterHFImport(w, r)
		return
	case "/router/hf/import/status":
		b.handleRouterHFImportStatus(w, r)
		return
	case "/router/hf/import/jobs":
		b.handleRouterHFImportMetadata(w, r)
		return
	case "/router/hf/import/config":
		b.handleRouterHFImportMetadata(w, r)
		return
	case "/router/hf/import/events":
		b.handleRouterHFImportMetadata(w, r)
		return
	case "/router/hf/import/residuals":
		b.handleRouterHFImportMetadata(w, r)
		return
	case "/router/hf/ollama/status":
		b.handleRouterHFOllamaStatus(w, r)
		return
	case "/router/hf/ollama/models":
		b.handleRouterHFOllamaModels(w, r)
		return
	case "/router/hf/ollama/pull":
		b.handleRouterHFOllamaPull(w, r)
		return
	case "/router/hf/ollama/delete":
		b.handleRouterHFOllamaDelete(w, r)
		return
	case "/router/hf/ollama/chat":
		b.handleRouterHFOllamaChat(w, r)
		return
	case "/router/hf/resolve":
		b.handleRouterHFResolve(w, r)
		return
	case "/router/hf/compatible":
		b.handleRouterHFCompatible(w, r)
		return
	case "/router/hf/ollama/pull-url":
		b.handleRouterHFOllamaPullURL(w, r)
		return
	case "/router/hf/ollama/sharded":
		b.handleRouterHFOllamaSharded(w, r)
		return
	case "/router/models/library":
		b.handleRouterModelsLibrary(w, r)
		return
	case "/router/factory-reset":
		b.handleRouterFactoryReset(w, r)
		return
	case "/router/upload-sysupgrade":
		b.handleRouterUploadSysupgrade(w, r)
		return
	case "/router/upload-tplink":
		b.handleRouterUploadTPLink(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/webapp/") {
		b.handleWebAppPortProxy(w, r)
		return
	}
	b.enforceLocalEgress(r)
	if b.applyLocalRouteAndCloudPassthrough(w, r, start) {
		return
	}

	if b.cfg.LanPassthrough {
		if targetHostPort, ok := b.resolveUpstreamTarget(""); ok {
			b.proxyTransparent(w, r, targetHostPort, "")
			return
		}
		b.proxyTransparent(w, r, b.openaiURL.Host, b.openaiURL.Host)
		return
	}

	if b.tryDispatchByHost(w, r, start) {
		return
	}

	// Route control-plane & multi-protocol endpoints:
	// - /manage/auth/*      -> device-ip/api/v1/* (Host: auth.api.tiiny.local)
	// - /manage/wifi/*      -> device-ip/api/v1/* (Host: wifi.api.tiiny)
	// - /manage/vault/*     -> device-ip/*        (Host: kb.tiiny.local)
	// - /manage/connector/* -> device-ip/*        (Host: connector.api.tiiny)
	// - /api/v1/*           -> device-ip/api/v1/* (models, npu, tasks, reboot, shutdown)
	// - /device.json        -> device-ip:39218/device.json
	// - /anthropic/*        -> Anthropic upstream
	// - /ollama/*           -> Ollama upstream
	// - /v1/*               -> OpenAI upstream (+ /v1/responses adapter, --web-tools)
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/models/"):
		b.handleSingleModelLookup(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/api/v1/models/import"):
		b.proxyDevice(w, r, tiinyAPIHost, r.URL.Path, start)
	case r.URL.Path == "/manage/auth/login":
		b.handleAuthLogin(w, r)
	case strings.HasPrefix(r.URL.Path, "/manage/auth/"):
		trimmed := "/api/v1/" + strings.TrimPrefix(r.URL.Path, "/manage/auth/")
		b.proxyDevice(w, r, "auth.api.tiiny.local", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/manage/wifi/"):
		trimmed := "/api/v1/" + strings.TrimPrefix(r.URL.Path, "/manage/wifi/")
		b.proxyDevice(w, r, "wifi.api.tiiny", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/manage/vault/"):
		trimmed := "/" + strings.TrimPrefix(r.URL.Path, "/manage/vault/")
		b.proxyDevice(w, r, "kb.tiiny.local", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/manage/connector/"):
		trimmed := "/" + strings.TrimPrefix(r.URL.Path, "/manage/connector/")
		b.proxyDevice(w, r, "connector.api.tiiny", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/manage/agents/"):
		trimmed := "/" + strings.TrimPrefix(r.URL.Path, "/manage/agents/")
		b.proxyDevice(w, r, "agents.api.tiiny", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/manage/p8800/"):
		trimmed := "/" + strings.TrimPrefix(r.URL.Path, "/manage/p8800/")
		b.proxyDevice(w, r, "p8800.api.tiiny", trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/api/v1/"):
		b.proxyDevice(w, r, "", r.URL.Path, start)
	case r.URL.Path == "/device.json":
		b.proxyDeviceDiscovery(w, r, start)
	case strings.HasPrefix(r.URL.Path, "/anthropic/"):
		trimmed := strings.TrimPrefix(r.URL.Path, "/anthropic")
		b.handleAnthropicRoute(w, r, trimmed, start)
	case strings.HasPrefix(r.URL.Path, "/ollama/"):
		trimmed := strings.TrimPrefix(r.URL.Path, "/ollama")
		b.proxyWithHost(w, r, b.ollamaURL, b.ollamaURL.Host, trimmed, start)
	case r.URL.Path == "/v1/responses" && r.Method == http.MethodPost && b.cfg.ResponsesMode == "translate":
		b.handleResponsesViaChat(w, r, start)
	case r.URL.Path == "/v1/chat/completions" && r.Method == http.MethodPost && b.cfg.WebTools && !b.cfg.OfflineMode &&
		!strings.EqualFold(r.Header.Get("X-EGRESS"), "local"):
		b.handleChatWithWebTools(w, r, start)
	default:
		b.proxyOpenAI(w, r, start)
	}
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

func readFreeRAMKB() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(ln, "MemAvailable:") || strings.HasPrefix(ln, "MemFree:") {
			var kb int64
			for _, f := range strings.Fields(ln) {
				if _, err := fmt.Sscanf(f, "%d", &kb); err == nil && kb > 0 {
					return kb
				}
			}
		}
	}
	return 0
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
	b.refreshTransport(r.Context())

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
	b.owuiMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"repo_url":           projectRepoURL,
		"clock_sane":         isClockSane(),
		"openwebui_up":       owuiUp,
		"openwebui_auth_ok":  owuiAuthOK,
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
	return b.callDeviceQueryLimited(ctx, base, method, path, rawQuery, hostHeader, body, 0)
}

func (b *Bridge) callDeviceQueryLimited(ctx context.Context, base *url.URL, method, path, rawQuery, hostHeader string, body []byte, maxResponseBytes int64) (int, []byte, error) {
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
			path != "/api/v1/account/auth" {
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

func (b *Bridge) prepareInferenceMap(r *http.Request, reqMap map[string]any) bool {
	return b.prepareInferenceMapWithWriter(nil, r, reqMap)
}

func (b *Bridge) prepareInferenceMapWithWriter(w http.ResponseWriter, r *http.Request, reqMap map[string]any) bool {
	changed := false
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
	if (b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0) && isGuardrailPath(r.URL.Path) {
		if applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars) {
			b.tokens.RecordTrim()
		}
		changed = true
	}
	if b.applyComputePlan(r, reqMap) {
		changed = true
	}
	if sm := b.resolveSmartModel(w, r, reqMap); sm != "" && sm != reqMap["model"] {
		reqMap["model"] = sm
		changed = true
	}
	if b.injectVaultRAGIfRequested(r, reqMap) {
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
		if !strings.HasPrefix(trimmed, "hf.co/") {
			b.ensureModelRunning(r.Context(), trimmed)
		}
	}
	return changed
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

func isLongRunningAdminRoute(path string) bool {
	return path == "/router/hf/ollama/pull" || path == "/router/logs/stream" || strings.HasSuffix(path, "/events")
}

func (b *Bridge) acquirePullSlot(ctx context.Context) bool {
	if b.pullSem == nil {
		return true
	}
	select {
	case b.pullSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(10 * time.Second):
		return false
	}
}

func (b *Bridge) releasePullSlot() {
	if b.pullSem == nil {
		return
	}
	select {
	case <-b.pullSem:
	default:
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
		if strings.HasPrefix(trimmed, route.prefix) && (strings.Contains(reqPath, "chat/completions") || strings.Contains(reqPath, "/responses")) {
			if base := b.activeDeviceURL(); base != nil {
				hostPort := net.JoinHostPort(base.Hostname(), b.ollamaPort())
				return "http://" + hostPort + route.path, hostPort, route.authKind
			}
		}
	}
	return "", "", "tiiny"
}

func (b *Bridge) applyTargetAuth(dst *http.Request, src *http.Request, authKind string) {
	if authKind == "openwebui" {
		if base := b.activeDeviceURL(); base != nil {
			owuiBase := b.openWebUIBase(base)
			if tok, err := b.openWebUIToken(dst.Context(), owuiBase); err == nil && tok != "" {
				dst.Header.Set("Authorization", "Bearer "+tok)
				return
			}
		}
	}
	b.applyUpstreamAuth(dst, src)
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

func persistentTLSCertPaths() (string, string) {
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
	if isWebSocketUpgrade(r) {
		if u, err := url.Parse(targetURL); err == nil {
			b.proxyTransparent(w, r, u.Host, hostHeader)
			return
		}
	}
	if r.Method == http.MethodPost && isInferencePath(r.URL.Path) {
		release, ok := b.acquireInferenceSlot(r.Context())
		if !ok {
			logDisconnect(r, start, "npu_queue", r.Context().Err())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"request_cancelled","message":"Request cancelled while waiting in NPU queue"}`)))
			return
		}
		defer release()
		b.ensureAuthFromRequest(r.Context(), r)
	}
	isLargeUpload := strings.HasPrefix(r.URL.Path, "/v1/files") || strings.HasPrefix(r.URL.Path, "/v1/audio/transcriptions") || strings.HasPrefix(r.URL.Path, "/v1/audio/translations") || strings.HasPrefix(r.URL.Path, "/manage/vault/")

	if r.Body != nil && isLargeUpload && r.Method == http.MethodPost && strings.Contains(r.URL.Path, "audio/") {
		if m := peekMultipartModel(r); m != "" {
			b.ensureModelRunning(r.Context(), m)
		}
	}
	var rawReq []byte
	authKind := "tiiny"
	localModel := ""
	baseTargetURL, baseHostHeader := targetURL, hostHeader
	var inferenceReq map[string]any
	if r.Body != nil && !isLargeUpload {
		var err error
		rawReq, err = io.ReadAll(r.Body)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
			return
		}
		if r.Method == http.MethodPost && isInferencePath(r.URL.Path) {
			var reqMap map[string]any
			if json.Unmarshal(rawReq, &reqMap) == nil {
				inferenceReq = reqMap
				if m, _ := reqMap["model"].(string); m != "" {
					if agentName, isAgent := parseTiinyAgentModel(m); isAgent {
						b.handleTiinyAgentChat(w, r, rawReq, agentName)
						return
					}
				}
				if b.prepareInferenceMapWithWriter(w, r, reqMap) {
					if updated, mErr := json.Marshal(reqMap); mErr == nil {
						rawReq = updated
					}
				}
				if prepareToolCallingProtocol(reqMap) {
					rawReq, _ = json.Marshal(reqMap)
				}
				if prepareStructuredOutput(reqMap, r.URL.Path) {
					rawReq, _ = json.Marshal(reqMap)
				}
				if m, _ := reqMap["model"].(string); m != "" {
					localModel = m
					if tURL, tHost, ak := b.resolveInferenceTarget(m, r.URL.Path); tURL != "" {
						targetURL = tURL
						hostHeader = tHost
						authKind = ak
					}
				}
			}
		}
	}
	_, scopedClient := bClientTokenFromReq(r)
	explicitClientRoute := (b.isAdminRequest(r) && strings.TrimSpace(r.Header.Get("X-Tiiny-Client")) != "") || scopedClient
	if localModel != "" && (w.Header().Get("X-Tiiny-Served-By") == "" || explicitClientRoute) {
		w.Header().Set("X-Tiiny-Served-By", "local:"+localModel)
	}

	maxAttempts := 3
	if isLargeUpload {
		maxAttempts = 1
	}

	var resp *http.Response
	authRefreshed := false
	degradedFallbackUsed := false
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		allowed, circuitName := b.circuits.Allow(targetURL)
		if !allowed && !degradedFallbackUsed && inferenceReq != nil {
			targetURL, hostHeader, authKind, localModel, rawReq, degradedFallbackUsed =
				b.switchToDegradedModel(r.Context(), r, inferenceReq, baseTargetURL, baseHostHeader)
			if degradedFallbackUsed {
				w.Header().Set("X-Tiiny-Served-By", "local:"+localModel)
				w.Header().Set("X-Tiiny-Degraded", "true")
				allowed, circuitName = b.circuits.Allow(targetURL)
			}
		}
		if !allowed {
			writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "circuit_open", "upstream circuit is open: "+circuitName)
			return
		}
		var bodyReader io.Reader
		if isLargeUpload {
			bodyReader = r.Body
		} else if rawReq != nil {
			bodyReader = bytes.NewReader(rawReq)
		}

		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bodyReader)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		upReq.Host = hostHeader
		if isLargeUpload && r.ContentLength > 0 {
			upReq.ContentLength = r.ContentLength
		}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			upReq.Header.Set("Content-Type", ct)
		}
		if acc := r.Header.Get("Accept"); acc != "" {
			upReq.Header.Set("Accept", acc)
		}
		if inst := r.Header.Get("X-Tiiny-Model-Instance"); inst != "" {
			upReq.Header.Set("X-Tiiny-Model-Instance", inst)
		}
		if egress := r.Header.Get("X-EGRESS"); egress != "" {
			upReq.Header.Set("X-EGRESS", egress)
		}
		b.applyTargetAuth(upReq, r, authKind)

		resp, err = b.httpClient.Do(upReq)
		if err != nil {
			b.circuits.Record(targetURL, false)
			logDisconnect(r, start, "upstream_do", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		b.circuits.Record(targetURL, circuitResponseHealthy(resp.StatusCode))

		if resp.StatusCode == http.StatusUnauthorized && authKind == "tiiny" && !authRefreshed {
			staleToken := b.auth.Get()
			refreshed, refreshErr := b.refreshTiinyAuth(r.Context(), staleToken)
			if refreshErr != nil {
				_ = resp.Body.Close()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(refreshErr.Error())))
				return
			}
			if refreshed {
				_ = resp.Body.Close()
				authRefreshed = true
				attempt--
				continue
			}
		}

		// Tiiny returns 529 when the model is still loading; wait Retry-After and retry transparently.
		if resp.StatusCode == 529 && attempt < maxAttempts {
			wait := parseRetryAfter(resp.Header.Get("Retry-After"))
			_ = resp.Body.Close()
			if b.cfg.Debug {
				log.Printf("%s %s -> 529 (model loading), retrying in %s (attempt %d/%d)", r.Method, r.URL.Path, wait, attempt, maxAttempts)
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(wait):
			}
			continue
		}
		break
	}
	defer resp.Body.Close()

	if inferenceReq != nil {
		fallback, readErr := isFallbackResponse(resp)
		nextModel, hasNext := nextFallbackModel(b.cfg.FallbackChain, localModel)
		if readErr == nil && fallback && hasNext && !degradedFallbackUsed {
			_ = resp.Body.Close()
			inferenceReq["model"] = nextModel
			rawReq, _ = json.Marshal(inferenceReq)
			b.ensureModelRunning(r.Context(), nextModel)
			targetURL, hostHeader, authKind = baseTargetURL, baseHostHeader, "tiiny"
			if routedURL, routedHost, routedAuth := b.resolveInferenceTarget(nextModel, r.URL.Path); routedURL != "" {
				targetURL, hostHeader, authKind = routedURL, routedHost, routedAuth
			}
			fallbackReq, requestErr := b.newProxyAttemptRequest(r, targetURL, hostHeader, authKind, rawReq)
			if requestErr == nil {
				resp, requestErr = b.httpClient.Do(fallbackReq)
			}
			if requestErr != nil {
				logDisconnect(r, start, "fallback_upstream_do", requestErr)
				writeOpenAIError(w, http.StatusBadGateway, "server_error", "fallback_upstream_error", requestErr.Error())
				return
			}
			localModel = nextModel
			w.Header().Set("X-Tiiny-Served-By", "local:"+localModel)
			defer resp.Body.Close()
		}
	}

	if resp.StatusCode >= 400 {
		rawErr, _ := io.ReadAll(resp.Body)
		if b.cfg.Debug {
			log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, resp.StatusCode, time.Since(start).Round(time.Millisecond))
		}
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			w.Header().Set("Retry-After", ra)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(normalizeErrorBytes(resp.StatusCode, rawErr))
		return
	}

	ctype := resp.Header.Get("Content-Type")
	if strings.Contains(ctype, "text/event-stream") || strings.Contains(ctype, "application/x-ndjson") {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(resp.StatusCode)
		flusher, _ := w.(http.Flusher)
		reader := bufio.NewReader(resp.Body)
		clientName := detectClientName(r)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				b.tokens.RecordStreamLineUsage(clientName, line)
				_, _ = w.Write(line)
				if flusher != nil {
					flusher.Flush()
				}
			}
			if err != nil {
				if err != io.EOF {
					logDisconnect(r, start, "sse_stream", err)
				}
				break
			}
		}
		if b.cfg.Debug {
			log.Printf("%s %s SSE -> %d (%s)", r.Method, r.URL.Path, resp.StatusCode, time.Since(start).Round(time.Millisecond))
		}
		return
	}

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		logDisconnect(r, start, "upstream_read", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
		return
	}

	if hasToolRequest(inferenceReq) && toolResponseNeedsRepair(rawResp) {
		repairResp, repairErr := b.retryToolCall(r, inferenceReq, targetURL, hostHeader, authKind)
		if repairErr != nil {
			writeOpenAIError(w, http.StatusBadGateway, "server_error", "tool_repair_error", repairErr.Error())
			return
		}
		defer repairResp.Body.Close()
		rawResp, err = io.ReadAll(repairResp.Body)
		resp = repairResp
		ctype = resp.Header.Get("Content-Type")
		if err != nil {
			writeOpenAIError(w, http.StatusBadGateway, "server_error", "tool_repair_read_error", err.Error())
			return
		}
	}
	if normalized, changed := normalizeToolResponse(rawResp); changed {
		rawResp = normalized
		ctype = "application/json"
	}
	if schema, structured := structuredResponseSchema(inferenceReq); structured && resp.StatusCode < http.StatusBadRequest {
		validationErr := validateStructuredResponse(rawResp, schema)
		if validationErr != nil {
			repairResp, repairErr := b.retryStructuredResponse(r, inferenceReq, validationErr, targetURL, hostHeader, authKind)
			if repairErr != nil {
				writeOpenAIError(w, http.StatusBadGateway, "server_error", "structured_output_retry_error", repairErr.Error())
				return
			}
			defer repairResp.Body.Close()
			rawResp, err = io.ReadAll(repairResp.Body)
			resp = repairResp
			ctype = resp.Header.Get("Content-Type")
			if err != nil {
				writeOpenAIError(w, http.StatusBadGateway, "server_error", "structured_output_retry_read_error", err.Error())
				return
			}
			if resp.StatusCode < http.StatusBadRequest {
				validationErr = validateStructuredResponse(rawResp, schema)
				if validationErr != nil {
					writeOpenAIError(w, http.StatusUnprocessableEntity, "invalid_request_error", "structured_output_invalid", validationErr.Error())
					return
				}
			}
		}
	}

	if isModels {
		if norm, err := normalizeModelsBytes(rawResp); err == nil {
			rawResp = norm
			ctype = "application/json"
		}
	} else if strings.Contains(ctype, "application/json") {
		b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
		if strings.HasPrefix(r.URL.Path, "/manage/auth/") {
			if tok := extractTokenFromJSON(rawResp); tok != "" {
				b.auth.Set(tok)
			}
		}
	}

	if ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(rawResp)
	if b.cfg.Debug || resp.StatusCode >= 400 {
		if resp.StatusCode >= 400 {
			preview := strings.TrimSpace(string(rawResp))
			if len(preview) > 180 {
				preview = preview[:180] + "..."
			}
			log.Printf("[%s] %s %s (host=%s) -> %d (%s): %s", detectClientName(r), r.Method, r.URL.Path, hostHeader, resp.StatusCode, time.Since(start).Round(time.Millisecond), preview)
		} else {
			log.Printf("[%s] %s %s -> %d (%s)", detectClientName(r), r.Method, r.URL.Path, resp.StatusCode, time.Since(start).Round(time.Millisecond))
		}
	}
}

func (b *Bridge) handleResponsesViaChat(w http.ResponseWriter, r *http.Request, start time.Time) {
	rawReq, err := io.ReadAll(r.Body)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	var reqMap map[string]any
	if err := json.Unmarshal(rawReq, &reqMap); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte("Invalid JSON: "+err.Error())))
		return
	}

	release, ok := b.acquireInferenceSlot(r.Context())
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"request_cancelled","message":"Request cancelled while waiting in NPU queue"}`)))
		return
	}
	defer release()
	b.ensureAuthFromRequest(r.Context(), r)

	chatReq := responsesToChatRequest(reqMap)
	b.prepareInferenceMapWithWriter(w, r, chatReq)
	localModel, _ := chatReq["model"].(string)
	_, scopedClient := bClientTokenFromReq(r)
	explicitClientRoute := (b.isAdminRequest(r) && strings.TrimSpace(r.Header.Get("X-Tiiny-Client")) != "") || scopedClient
	if localModel != "" && (w.Header().Get("X-Tiiny-Served-By") == "" || explicitClientRoute) {
		w.Header().Set("X-Tiiny-Served-By", "local:"+localModel)
	}
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")
	baseTargetURL, baseHostHeader := targetURL, hostHeader
	authKind := "tiiny"
	if m, _ := chatReq["model"].(string); m != "" {
		if tURL, tHost, ak := b.resolveInferenceTarget(m, "/v1/responses"); tURL != "" {
			targetURL = tURL
			hostHeader = tHost
			authKind = ak
		}
	}
	chatBytes, _ := json.Marshal(chatReq)

	var resp *http.Response
	authRefreshed := false
	degradedFallbackUsed := false
	for attempt := 1; attempt <= 3; attempt++ {
		allowed, circuitName := b.circuits.Allow(targetURL)
		if !allowed && !degradedFallbackUsed {
			targetURL, hostHeader, authKind, localModel, chatBytes, degradedFallbackUsed =
				b.switchToDegradedModel(r.Context(), r, chatReq, baseTargetURL, baseHostHeader)
			if degradedFallbackUsed {
				w.Header().Set("X-Tiiny-Served-By", "local:"+localModel)
				w.Header().Set("X-Tiiny-Degraded", "true")
				allowed, circuitName = b.circuits.Allow(targetURL)
			}
		}
		if !allowed {
			writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "circuit_open", "upstream circuit is open: "+circuitName)
			return
		}
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(chatBytes))
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		upReq.Host = hostHeader
		upReq.Header.Set("Content-Type", "application/json")
		if egress := r.Header.Get("X-EGRESS"); egress != "" {
			upReq.Header.Set("X-EGRESS", egress)
		}
		b.applyTargetAuth(upReq, r, authKind)

		resp, err = b.httpClient.Do(upReq)
		if err != nil {
			b.circuits.Record(targetURL, false)
			logDisconnect(r, start, "upstream_do", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		b.circuits.Record(targetURL, circuitResponseHealthy(resp.StatusCode))
		if resp.StatusCode == http.StatusUnauthorized && authKind == "tiiny" && !authRefreshed {
			staleToken := b.auth.Get()
			refreshed, refreshErr := b.refreshTiinyAuth(r.Context(), staleToken)
			if refreshErr != nil {
				_ = resp.Body.Close()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(refreshErr.Error())))
				return
			}
			if refreshed {
				_ = resp.Body.Close()
				authRefreshed = true
				attempt--
				continue
			}
		}
		if resp.StatusCode == 529 && attempt < 3 {
			delay := parseRetryAfter(resp.Header.Get("Retry-After"))
			_ = resp.Body.Close()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
			continue
		}
		break
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		rawErr, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(normalizeErrorBytes(resp.StatusCode, rawErr))
		return
	}

	stream, _ := chatReq["stream"].(bool)
	model, _ := chatReq["model"].(string)

	if !stream {
		rawResp, _ := io.ReadAll(resp.Body)
		var chatResp map[string]any
		if err := json.Unmarshal(rawResp, &chatResp); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
		writeJSON(w, http.StatusOK, chatToResponsesResponse(chatResp, model))
		if b.cfg.Debug {
			log.Printf("POST /v1/responses(->chat) -> 200 (%s)", time.Since(start).Round(time.Millisecond))
		}
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	respID := randID("resp")
	msgID := randID("msg")
	sendSSE := func(event string, data any) {
		payload, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
		if flusher != nil {
			flusher.Flush()
		}
	}

	sendSSE("response.created", map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": respID, "object": "response", "status": "in_progress", "model": model},
	})
	sendSSE("response.output_item.added", map[string]any{
		"type":         "response.output_item.added",
		"output_index": 0,
		"item":         map[string]any{"id": msgID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}},
	})

	type streamTC struct {
		outIdx int
		itemID string
		callID string
		name   string
		args   strings.Builder
	}
	tcMap := map[int]*streamTC{}
	var tcOrder []int

	var fullText strings.Builder
	clientName := detectClientName(r)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		b.tokens.RecordStreamLineUsage(clientName, []byte(line))
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		dataStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if dataStr == "[DONE]" {
			break
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(dataStr), &chunk); err != nil {
			continue
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		c0, _ := choices[0].(map[string]any)
		delta, _ := c0["delta"].(map[string]any)
		if textDelta, ok := delta["content"].(string); ok && textDelta != "" {
			fullText.WriteString(textDelta)
			sendSSE("response.output_text.delta", map[string]any{
				"type":          "response.output_text.delta",
				"item_id":       msgID,
				"output_index":  0,
				"content_index": 0,
				"delta":         textDelta,
			})
		}
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for _, rawTC := range tcs {
				tcm, ok := rawTC.(map[string]any)
				if !ok {
					continue
				}
				idx := int(int64FromAny(tcm["index"]))
				st, exists := tcMap[idx]
				if !exists {
					callID, _ := tcm["id"].(string)
					if callID == "" {
						callID = randID("call")
					}
					fnName := ""
					if fn, ok := tcm["function"].(map[string]any); ok {
						fnName, _ = fn["name"].(string)
					}
					st = &streamTC{
						outIdx: 1 + len(tcOrder),
						itemID: randID("fc"),
						callID: callID,
						name:   fnName,
					}
					tcMap[idx] = st
					tcOrder = append(tcOrder, idx)
					sendSSE("response.output_item.added", map[string]any{
						"type":         "response.output_item.added",
						"output_index": st.outIdx,
						"item": map[string]any{
							"id":        st.itemID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   st.callID,
							"name":      st.name,
							"arguments": "",
						},
					})
				}
				if fn, ok := tcm["function"].(map[string]any); ok {
					if argDelta, ok := fn["arguments"].(string); ok && argDelta != "" {
						st.args.WriteString(argDelta)
						sendSSE("response.function_call_arguments.delta", map[string]any{
							"type":         "response.function_call_arguments.delta",
							"item_id":      st.itemID,
							"output_index": st.outIdx,
							"delta":        argDelta,
						})
					}
				}
			}
		}
	}

	joined := fullText.String()
	sendSSE("response.output_text.done", map[string]any{
		"type":          "response.output_text.done",
		"item_id":       msgID,
		"output_index":  0,
		"content_index": 0,
		"text":          joined,
	})
	outputItems := []any{
		map[string]any{
			"id":     msgID,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{
				map[string]any{"type": "output_text", "text": joined, "annotations": []any{}},
			},
		},
	}
	for _, idx := range tcOrder {
		st := tcMap[idx]
		argStr := st.args.String()
		sendSSE("response.function_call_arguments.done", map[string]any{
			"type":         "response.function_call_arguments.done",
			"item_id":      st.itemID,
			"output_index": st.outIdx,
			"arguments":    argStr,
		})
		fcItem := map[string]any{
			"id":        st.itemID,
			"type":      "function_call",
			"status":    "completed",
			"call_id":   st.callID,
			"name":      st.name,
			"arguments": argStr,
		}
		sendSSE("response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": st.outIdx,
			"item":         fcItem,
		})
		outputItems = append(outputItems, fcItem)
	}
	sendSSE("response.completed", map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     respID,
			"object": "response",
			"status": "completed",
			"model":  model,
			"output": outputItems,
		},
	})
	if b.cfg.Debug {
		log.Printf("POST /v1/responses(->chat) SSE -> 200 (%s)", time.Since(start).Round(time.Millisecond))
	}
}

func responsesToChatRequest(req map[string]any) map[string]any {
	var messages []map[string]any
	if inst, ok := req["instructions"].(string); ok && strings.TrimSpace(inst) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": inst})
	}

	switch inp := req["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": inp})
	case []any:
		for _, item := range inp {
			switch it := item.(type) {
			case string:
				messages = append(messages, map[string]any{"role": "user", "content": it})
			case map[string]any:
				if it["type"] == "function_call_output" {
					messages = append(messages, map[string]any{
						"role":         "tool",
						"tool_call_id": it["call_id"],
						"content":      it["output"],
					})
					continue
				}
				role, _ := it["role"].(string)
				if role == "" {
					role = "user"
				} else if role == "developer" {
					role = "system"
				}
				content := it["content"]
				if parts, ok := content.([]any); ok {
					var texts []string
					for _, p := range parts {
						if pm, ok := p.(map[string]any); ok {
							if t, ok := pm["text"].(string); ok {
								texts = append(texts, t)
							}
						} else if ps, ok := p.(string); ok {
							texts = append(texts, ps)
						}
					}
					content = strings.Join(texts, "\n")
				}
				messages = append(messages, map[string]any{"role": role, "content": content})
			}
		}
	}

	stream, _ := req["stream"].(bool)
	out := map[string]any{
		"model":    req["model"],
		"messages": messages,
		"stream":   stream,
	}
	if temp, ok := req["temperature"]; ok && temp != nil {
		out["temperature"] = temp
	}
	if maxTok, ok := req["max_output_tokens"]; ok && maxTok != nil {
		out["max_tokens"] = maxTok
	}
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		var chatTools []map[string]any
		for _, t := range tools {
			tm, ok := t.(map[string]any)
			if !ok || tm["type"] != "function" {
				continue
			}
			if fn, ok := tm["function"].(map[string]any); ok {
				chatTools = append(chatTools, map[string]any{"type": "function", "function": fn})
			} else {
				chatTools = append(chatTools, map[string]any{
					"type": "function",
					"function": map[string]any{
						"name":        tm["name"],
						"description": tm["description"],
						"parameters":  tm["parameters"],
					},
				})
			}
		}
		if len(chatTools) > 0 {
			out["tools"] = chatTools
		}
	}
	return out
}

func chatToResponsesResponse(chatResp map[string]any, fallbackModel string) map[string]any {
	var msg map[string]any
	if choices, ok := chatResp["choices"].([]any); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]any); ok {
			msg, _ = c0["message"].(map[string]any)
		}
	}
	text, _ := msg["content"].(string)
	respID := randID("resp")
	msgID := randID("msg")

	var output []any
	if text != "" {
		output = append(output, map[string]any{
			"id":     msgID,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{
				map[string]any{"type": "output_text", "text": text, "annotations": []any{}},
			},
		})
	}
	if tcs, ok := msg["tool_calls"].([]any); ok {
		for _, tc := range tcs {
			tcm, ok := tc.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := tcm["function"].(map[string]any)
			id, _ := tcm["id"].(string)
			if id == "" {
				id = randID("call")
			}
			output = append(output, map[string]any{
				"id":        id,
				"type":      "function_call",
				"call_id":   id,
				"name":      fn["name"],
				"arguments": fn["arguments"],
				"status":    "completed",
			})
		}
	}

	model, _ := chatResp["model"].(string)
	if model == "" {
		model = fallbackModel
	}
	usage, _ := chatResp["usage"].(map[string]any)
	return map[string]any{
		"id":          respID,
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
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func isClockSane() bool {
	return time.Now().Year() >= 2025
}

func (b *Bridge) syncClockFromDevice(ctx context.Context) {
	if isClockSane() {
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
		if t, pErr := http.ParseTime(dateHdr); pErr == nil && t.Year() >= 2025 {
			tv := syscall.NsecToTimeval(t.UnixNano())
			_ = syscall.Settimeofday(&tv)
			log.Printf("[clock] synced system clock from Tiiny Date header: %s", t.UTC().Format(time.RFC3339))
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
	var pinIntervalSec int

	flag.StringVar(&cfg.ListenAddr, "listen", envOr("BRIDGE_LISTEN", "127.0.0.1:11435"), "Listen address (use 0.0.0.0:11435 on router)")
	flag.StringVar(&cfg.LocalDomain, "local-domain", envOr("BRIDGE_LOCAL_DOMAIN", "tiiny-bridge.local"), "Local mDNS/LAN domain name advertised in /health")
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
	flag.IntVar(&pinIntervalSec, "pin-interval", 20, "Model watchdog check interval in seconds")
	flag.BoolVar(&cfg.PinForceReload, "pin-force-reload", os.Getenv("TIINY_PIN_FORCE_RELOAD") == "true", "If start fails, call unload_all then start again")
	flag.BoolVar(&cfg.WebTools, "web-tools", os.Getenv("TIINY_WEB_TOOLS") == "true", "Inject web_search/web_fetch tools for non-streaming chat without client tools")
	flag.IntVar(&cfg.MaxOutputTokens, "max-output-tokens", 0, "Optional cap on max_tokens / max_output_tokens (0 = unlimited)")
	flag.IntVar(&cfg.MaxContextChars, "max-context-chars", 0, "Optional max prompt/messages char budget before trimming oldest turns (0 = disabled)")
	flag.StringVar(&cfg.ModelMap, "model-map", os.Getenv("TIINY_MODEL_MAP"), "Comma-separated model rewrites (e.g. deepseek-chat=Qwen/Qwen3-Coder-Next,*=Qwen/Qwen3-Coder-Next)")
	flag.StringVar(&cfg.DefaultModel, "default-model", os.Getenv("TIINY_DEFAULT_MODEL"), "Fallback model ID when request model is empty")
	flag.StringVar(&cfg.HelperModel, "helper-model", os.Getenv("TIINY_HELPER_MODEL"), "Optional fast helper model ID when X-Tiiny-Helper: true or model=helper/fast")
	flag.StringVar(&cfg.VisionModel, "vision-model", os.Getenv("TIINY_VISION_MODEL"), "Optional model ID for tiiny-auto vision/image requests (falls back to --default-model)")
	flag.StringVar(&cfg.FallbackChain, "fallback-chain", os.Getenv("TIINY_FALLBACK_CHAIN"), "Optional fallback model chain, e.g. model-a>model-b")
	flag.BoolVar(&cfg.MockModel, "mock-model", os.Getenv("TIINY_MOCK_MODEL") == "true", "Enable deterministic tiiny-mock inference for offline CI and app tests")
	flag.IntVar(&timeoutSec, "timeout", 240, "Upstream response header timeout in seconds")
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

	log.SetOutput(io.MultiWriter(os.Stderr, globalLogBuf))

	cfg.Timeout = time.Duration(timeoutSec) * time.Second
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

	botCtx, botCancel := context.WithCancel(context.Background())
	defer botCancel()
	b.goSafe("boot-init", func() {
		b.waitForDeviceBoot(botCtx)
		if !isClockSane() {
			log.Printf("[clock] WARNING: system clock %s is before 2025; attempting sync from Tiiny", time.Now().UTC().Format(time.RFC3339))
			b.syncClockFromDevice(botCtx)
		}
		if cfg.TiinyPassword != "" && b.auth.Get() == "" {
			if code, _, lErr := b.loginWithPassword(botCtx, cfg.TiinyPassword); lErr == nil && code < 400 && b.auth.Get() != "" {
				log.Println("[auth] auto-login succeeded; Tiiny token captured in memory")
			} else {
				log.Printf("[auth] auto-login failed (http=%d err=%v)", code, lErr)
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

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           b,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	b.goSafe("http-server", func() {
		log.Printf("tiiny-bridge (Go) listening on %s -> openai=%s responses_mode=%s tiiny_key=%s bridge_auth=%v repo=%s",
			cfg.ListenAddr, cfg.OpenAIUpstream, cfg.ResponsesMode, maskSecret(cfg.TiinyAPIKey), cfg.BridgeToken != "", projectRepoURL)
		var serveErr error
		if cfg.TLSAuto && (cfg.TLSCert == "" || cfg.TLSKey == "") {
			cfg.TLSCert, cfg.TLSKey = persistentTLSCertPaths()
			if cErr := ensureSelfSignedCert(cfg.TLSCert, cfg.TLSKey, cfg.LocalDomain, cfg.DynDNSDomain); cErr != nil {
				log.Fatalf("tls-auto cert error: %v", cErr)
			}
			log.Printf("[tls] auto-generated self-signed HTTPS cert (%s)", cfg.TLSCert)
		}
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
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
	log.Println("tiiny-bridge stopped.")
}
