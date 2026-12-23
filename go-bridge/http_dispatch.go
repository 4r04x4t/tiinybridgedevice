package main

import (
	"net/http"
	"strings"
	"time"
)

func (b *Bridge) handlePublicHTTPRoute(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == "/" || r.URL.Path == "/ui":
		b.handleWebUI(w, r)
	case r.URL.Path == "/manifest.json":
		b.handlePWAManifest(w, r)
	case r.URL.Path == "/sw.js":
		b.handlePWAServiceWorker(w, r)
	case r.URL.Path == "/i18n" || strings.HasPrefix(r.URL.Path, "/i18n/"):
		b.handleI18n(w, r)
	case strings.HasPrefix(r.URL.Path, "/cgi-bin/luci"):
		http.Redirect(w, r, "/", http.StatusFound)
	case r.URL.Path == "/health":
		b.handleHealth(w, r)
	default:
		return false
	}
	return true
}

func setBridgeRequestID(w http.ResponseWriter, r *http.Request) {
	requestID := strings.TrimSpace(r.Header.Get("X-Tiiny-Request-Id"))
	if requestID == "" {
		requestID = strings.TrimSpace(r.Header.Get("X-Request-Id"))
	}
	if requestID == "" {
		requestID = randID("req")
	}
	w.Header().Set("X-Tiiny-Request-Id", requestID)
}

func (b *Bridge) handleBridgeMetadataRoute(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == "/router/about":
		b.handleRouterAbout(w, r)
	case r.URL.Path == "/telegram/webhook" && r.Method == http.MethodPost:
		b.handleTelegramWebhook(w, r)
	default:
		return false
	}
	return true
}

// isLargeUploadPath lists the only routes exempt from the request body cap
// (--max-body-bytes, 4 MiB by default). It must stay in step with the routes
// that really stream their body: everything else is read into memory. The
// one Host-based exception, the Vault subdomain, is not listed here: its cap
// is lifted only once the request reaches the Vault dispatch (domains.go,
// uncapStreamedUpload), so the cap stays on every bridge route whatever the
// Host says.
func isLargeUploadPath(path string) bool {
	return proxyLargeUploadPath(path) ||
		path == "/router/upload-sysupgrade" ||
		path == "/router/upload-tplink"
}

func (b *Bridge) handleBridgePreAuthPolicy(w http.ResponseWriter, r *http.Request) bool {
	if hasAmbiguousControlPath(r.URL.Path) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_path", "path must not contain empty, \".\" or \"..\" segments")
		return true
	}
	if r.Body != nil && !isLargeUploadPath(r.URL.Path) {
		capRequestBody(w, r, b.requestBodyCap(r))
	}
	if isAdminRoute(r.URL.Path) && !isLANOrLoopback(r.RemoteAddr) {
		recordAudit(r, "admin_wan_block", "denied", "")
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
			"message": "admin routes are restricted to LAN/RFC1918/VPN clients",
			"type":    "permission_error",
			"code":    "admin_lan_only",
		}})
		return true
	}
	if b.isKioskCredential(r) && !b.kioskRequestAllowed(r) {
		recordAudit(r, "kiosk_write_block", "denied", r.URL.Path)
		writeKioskForbidden(w)
		return true
	}
	return b.refuseDeclaredOversizedBody(w, r)
}

func (b *Bridge) handleBridgeAuthentication(w http.ResponseWriter, r *http.Request) bool {
	remoteIP := requestRemoteIP(r.RemoteAddr)
	exemptThrottle := isLoopbackRemote(r.RemoteAddr)
	if !exemptThrottle {
		if delay := b.authFailures.RetryAfter(remoteIP); delay > 0 {
			writeAuthThrottle(w, delay)
			return true
		}
	}
	if !b.checkBridgeAuth(r) {
		return b.rejectBridgeAuthentication(w, r, remoteIP, exemptThrottle)
	}
	b.authFailures.Clear(remoteIP)
	b.markAgentPrivilege(r)
	// Reading usage must not spend the quota it reports on.
	if isStatsReadPath(r.URL.Path) {
		return false
	}
	if ok, message := b.checkClientQuota(r); !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{
			"message": message,
			"type":    "rate_limit_error",
			"code":    "rate_limit_exceeded",
		}})
		return true
	}
	return false
}

// hasKnownCredential reports whether the request carries a valid token that
// merely lacks permission for this route. Such a request is refused, but it is
// not a guessing attempt and must not feed the auth-failure limiter: otherwise
// a WebUI opened with a client token locks the admin out of the same address.
func (b *Bridge) hasKnownCredential(r *http.Request) bool {
	if b.isKioskCredential(r) {
		return true
	}
	tok := extractClientBearerOrKey(r)
	if tok == "" {
		return false
	}
	if _, ok := matchClientTokenInList(b.cfg.ClientTokens, tok); ok {
		return true
	}
	_, ok := matchEphemeralToken(tok)
	return ok
}

// countsAsAuthFailure reports whether a refused request is a wrong guess that
// the auth-failure limiter must count against its address. A request without
// any token is not: it is refused, but a page that polls a protected route
// before its token is entered would otherwise throttle the whole address,
// including the admin on it.
func (b *Bridge) countsAsAuthFailure(r *http.Request) bool {
	return extractClientBearerOrKey(r) != "" && !b.hasKnownCredential(r)
}

func (b *Bridge) rejectBridgeAuthentication(w http.ResponseWriter, r *http.Request, remoteIP string, exempt bool) bool {
	delay := time.Duration(0)
	if !exempt && b.countsAsAuthFailure(r) {
		recorded, newlyLocked := b.authFailures.Record(remoteIP)
		delay = recorded
		if newlyLocked {
			recordAuditAs("unverified", remoteIP, "auth_lockout", "locked", "")
			b.alertAuthLockout(r.Context(), remoteIP)
		}
	}
	if delay > 0 {
		writeAuthThrottle(w, delay)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write(normalizeErrorBytes(http.StatusUnauthorized,
		[]byte(`{"error":"unauthorized","message":"Invalid or missing bridge token"}`)))
	return true
}

// isStatsReadPath reports the usage routes. They list client token names,
// per-client usage and the upstream hosts, so they are client routes (any
// bridge token, or open mode) that a kiosk token may read; they are exempt
// from the client quota.
func isStatsReadPath(path string) bool {
	return path == "/stats" || path == "/metrics" || path == "/stats/history"
}

// handleBridgeStatsRoute serves the usage routes after authentication.
func (b *Bridge) handleBridgeStatsRoute(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/metrics":
		b.handleMetrics(w, r)
	case "/stats":
		stats := b.tokens.SnapshotWithClients()
		stats["background_panics"] = supervisorPanicSnapshot()
		stats["circuits"] = b.circuits.Snapshot()
		writeJSON(w, http.StatusOK, stats)
	case "/stats/history":
		b.handleStatsHistory(w, r)
	default:
		return false
	}
	return true
}

func (b *Bridge) handleImmediateBridgeRoute(w http.ResponseWriter, r *http.Request) bool {
	if b.handleBridgeStatsRoute(w, r) {
		return true
	}
	if r.Method == http.MethodPost && r.Header.Get("X-Tiiny-Telegram-Chat-ID") != "" &&
		(r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/v1/responses") {
		b.handleAsyncTelegramInference(w, r, r.URL.Path == "/v1/responses")
		return true
	}
	if r.URL.Path == "/mcp" {
		b.handleMCPHTTP(w, r)
		return true
	}
	return false
}

func (b *Bridge) acquireBridgeRouteSlot(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if isLongRunningAdminRoute(r.URL.Path) {
		release := b.acquireLongRunningSlot(r.Context(), r.URL.Path)
		if release == nil {
			writeLongRunningBusy(w, r.URL.Path)
			return nil, false
		}
		return release, true
	}
	if strings.HasPrefix(r.URL.Path, "/router/") {
		if !b.acquireAdminSlot(r.Context()) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{
				"message": "router busy", "type": "server_error", "code": "router_busy",
			}})
			return nil, false
		}
		return b.releaseAdminSlot, true
	}
	return func() {}, true
}

func (b *Bridge) handleSpecialBridgeRoute(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == "/v1/batch" || strings.HasPrefix(r.URL.Path, "/v1/batch/"):
		b.handleBatchAPI(w, r)
	case strings.HasPrefix(r.URL.Path, "/router/telegram/approvals"):
		b.handleRouterTelegramApprovals(w, r)
	case b.handleMockInference(w, r):
		return true
	case strings.HasPrefix(r.URL.Path, "/router/modeltest"):
		b.handleRouterModelTest(w, r)
	case strings.HasPrefix(r.URL.Path, "/router/local-session/"):
		b.handleRouterLocalSession(w, r)
	case strings.HasPrefix(r.URL.Path, "/router/research"):
		b.handleRouterResearch(w, r)
	case strings.HasPrefix(r.URL.Path, "/router/agents"):
		b.handleRouterAgents(w, r)
	case isExtMCPRoute(r.URL.Path):
		b.handleRouterExtMCP(w, r)
	case r.URL.Path == "/.well-known/agent.json":
		b.handleA2AAgentCard(w, r)
	case r.URL.Path == "/a2a/tasks":
		b.handleA2ATask(w, r)
	default:
		return false
	}
	return true
}

type bridgeRouteKind uint8

const (
	routePresets bridgeRouteKind = iota
	routeWebhooks
	routePipelines
	routeInfo
	routeAutostart
	routeDevices
	routeDeviceSelect
	routeTelegram
	routeTelegramCommand
	routeWifi
	routeTransport
	routeLogs
	routeLogsLevel
	routeLogsStream
	routeLogsReport
	routeAudit
	routeVPN
	routeSelfTest
	routeDynDNS
	routeToken
	routeConfigExport
	routeConfigImport
	routeSettings
	routeClientConfig
	routeAliases
	routeRoute
	routeEphemeralToken
	routeOpenWebUIAccount
	routeMemoryStopWebApps
	routeTime
	routeHFSearch
	routeHFFiles
	routeHFImportToolkits
	routeHFImportInspect
	routeHFImport
	routeHFImportStatus
	routeHFImportMetadata
	routeHFOllamaStatus
	routeHFOllamaModels
	routeHFOllamaPull
	routeHFOllamaDelete
	routeHFOllamaChat
	routeHFResolve
	routeHFCompatible
	routeHFOllamaPullURL
	routeHFOllamaSharded
	routeHFOllamaPS
	routeHFOllamaLoad
	routeHFOllamaUnload
	routeHFMemory
	routeModelsLibrary
	routeFactoryReset
	routeUploadSysupgrade
	routeUploadTPLink
)

var bridgeCoreRoutes = map[string]bridgeRouteKind{
	"/router/presets":             routePresets,
	"/router/webhooks":            routeWebhooks,
	"/router/pipelines":           routePipelines,
	"/router/info":                routeInfo,
	"/router/autostart":           routeAutostart,
	"/router/devices":             routeDevices,
	"/router/devices/select":      routeDeviceSelect,
	"/router/telegram":            routeTelegram,
	"/router/telegram/command":    routeTelegramCommand,
	"/router/wifi":                routeWifi,
	"/router/transport":           routeTransport,
	"/router/logs":                routeLogs,
	"/router/logs/level":          routeLogsLevel,
	"/router/logs/stream":         routeLogsStream,
	"/router/logs/report":         routeLogsReport,
	"/router/audit":               routeAudit,
	"/router/vpn":                 routeVPN,
	"/router/selftest":            routeSelfTest,
	"/router/dyndns":              routeDynDNS,
	"/router/token":               routeToken,
	"/router/config/export":       routeConfigExport,
	"/router/config/import":       routeConfigImport,
	"/router/settings":            routeSettings,
	"/router/client-config":       routeClientConfig,
	"/router/route/aliases":       routeAliases,
	"/router/route":               routeRoute,
	"/router/tokens/ephemeral":    routeEphemeralToken,
	"/router/openwebui-account":   routeOpenWebUIAccount,
	"/router/memory/stop-webapps": routeMemoryStopWebApps,
	"/router/time":                routeTime,
	"/router/factory-reset":       routeFactoryReset,
	"/router/upload-sysupgrade":   routeUploadSysupgrade,
	"/router/upload-tplink":       routeUploadTPLink,
}

var bridgeHFRoutes = map[string]bridgeRouteKind{
	"/router/hf/search":           routeHFSearch,
	"/router/hf/files":            routeHFFiles,
	"/router/hf/import/toolkits":  routeHFImportToolkits,
	"/router/hf/import/inspect":   routeHFImportInspect,
	"/router/hf/import":           routeHFImport,
	"/router/hf/import/status":    routeHFImportStatus,
	"/router/hf/import/jobs":      routeHFImportMetadata,
	"/router/hf/import/config":    routeHFImportMetadata,
	"/router/hf/import/events":    routeHFImportMetadata,
	"/router/hf/import/residuals": routeHFImportMetadata,
	"/router/hf/ollama/status":    routeHFOllamaStatus,
	"/router/hf/ollama/models":    routeHFOllamaModels,
	"/router/hf/ollama/pull":      routeHFOllamaPull,
	"/router/hf/ollama/delete":    routeHFOllamaDelete,
	"/router/hf/ollama/chat":      routeHFOllamaChat,
	"/router/hf/resolve":          routeHFResolve,
	"/router/hf/compatible":       routeHFCompatible,
	"/router/hf/ollama/pull-url":  routeHFOllamaPullURL,
	"/router/hf/ollama/sharded":   routeHFOllamaSharded,
	"/router/hf/ollama/ps":        routeHFOllamaPS,
	"/router/hf/ollama/load":      routeHFOllamaLoad,
	"/router/hf/ollama/unload":    routeHFOllamaUnload,
	"/router/hf/memory":           routeHFMemory,
	"/router/models/library":      routeModelsLibrary,
}

func (b *Bridge) handleExactBridgeRoute(w http.ResponseWriter, r *http.Request) bool {
	if kind, ok := bridgeCoreRoutes[r.URL.Path]; ok {
		b.handleCoreBridgeRoute(kind, w, r)
		return true
	}
	if kind, ok := bridgeHFRoutes[r.URL.Path]; ok {
		b.handleHFBridgeRoute(kind, w, r)
		return true
	}
	return false
}

func (b *Bridge) handleCoreBridgeRoute(kind bridgeRouteKind, w http.ResponseWriter, r *http.Request) {
	if kind <= routeLogsReport {
		b.handleCoreBridgePrimaryRoute(kind, w, r)
		return
	}
	if kind <= routeTime {
		b.handleCoreBridgeControlRoute(kind, w, r)
		return
	}
	b.handleCoreBridgeMaintenanceRoute(kind, w, r)
}

func (b *Bridge) handleCoreBridgePrimaryRoute(kind bridgeRouteKind, w http.ResponseWriter, r *http.Request) {
	switch kind {
	case routePresets:
		b.handleRouterPresets(w, r)
	case routeWebhooks:
		b.handleRouterWebhooks(w, r)
	case routePipelines:
		b.handleRouterPipelines(w, r)
	case routeInfo:
		b.handleRouterInfo(w, r)
	case routeAutostart:
		b.handleRouterAutoStart(w, r)
	case routeDevices:
		b.handleRouterDevices(w, r)
	case routeDeviceSelect:
		b.handleRouterDeviceSelect(w, r)
	case routeTelegram:
		b.handleRouterTelegram(w, r)
	case routeTelegramCommand:
		b.handleRouterTelegramCommand(w, r)
	case routeWifi:
		b.handleRouterWifi(w, r)
	case routeTransport:
		b.handleRouterTransport(w, r)
	case routeLogs:
		b.handleRouterLogs(w, r)
	case routeLogsLevel:
		b.handleRouterLogsLevel(w, r)
	case routeLogsStream:
		b.handleRouterLogsStream(w, r)
	case routeLogsReport:
		b.handleRouterLogsReport(w, r)
	}
}

func (b *Bridge) handleCoreBridgeControlRoute(kind bridgeRouteKind, w http.ResponseWriter, r *http.Request) {
	switch kind {
	case routeAudit:
		b.handleRouterAudit(w, r)
	case routeVPN:
		b.handleRouterVPN(w, r)
	case routeSelfTest:
		b.handleRouterSelfTest(w, r)
	case routeDynDNS:
		b.handleRouterDynDNS(w, r)
	case routeToken:
		b.handleRouterToken(w, r)
	case routeConfigExport:
		b.handleRouterConfigExport(w, r)
	case routeConfigImport:
		b.handleRouterConfigImport(w, r)
	case routeSettings:
		b.handleRouterSettings(w, r)
	case routeClientConfig:
		b.handleRouterClientConfig(w, r)
	case routeAliases:
		b.handleRouterRouteAliases(w, r)
	case routeRoute:
		b.handleRouterRoute(w, r)
	case routeEphemeralToken:
		b.handleRouterEphemeralToken(w, r)
	case routeOpenWebUIAccount:
		b.handleRouterOpenWebUIAccount(w, r)
	case routeMemoryStopWebApps:
		b.handleRouterMemoryStopWebApps(w, r)
	case routeTime:
		b.handleRouterTime(w, r)
	}
}

func (b *Bridge) handleCoreBridgeMaintenanceRoute(kind bridgeRouteKind, w http.ResponseWriter, r *http.Request) {
	switch kind {
	case routeFactoryReset:
		b.handleRouterFactoryReset(w, r)
	case routeUploadSysupgrade:
		b.handleRouterUploadSysupgrade(w, r)
	case routeUploadTPLink:
		b.handleRouterUploadTPLink(w, r)
	}
}

func (b *Bridge) handleHFBridgeRoute(kind bridgeRouteKind, w http.ResponseWriter, r *http.Request) {
	switch kind {
	case routeHFSearch:
		b.handleRouterHFSearch(w, r)
	case routeHFFiles:
		b.handleRouterHFFiles(w, r)
	case routeHFImportToolkits:
		b.handleRouterHFImportToolkits(w, r)
	case routeHFImportInspect:
		b.handleRouterHFImportInspect(w, r)
	case routeHFImport:
		b.handleRouterHFImport(w, r)
	case routeHFImportStatus:
		b.handleRouterHFImportStatus(w, r)
	case routeHFImportMetadata:
		b.handleRouterHFImportMetadata(w, r)
	case routeHFOllamaStatus:
		b.handleRouterHFOllamaStatus(w, r)
	case routeHFOllamaModels:
		b.handleRouterHFOllamaModels(w, r)
	case routeHFOllamaPull:
		b.handleRouterHFOllamaPull(w, r)
	case routeHFOllamaDelete:
		b.handleRouterHFOllamaDelete(w, r)
	case routeHFOllamaChat:
		b.handleRouterHFOllamaChat(w, r)
	case routeHFResolve:
		b.handleRouterHFResolve(w, r)
	case routeHFCompatible:
		b.handleRouterHFCompatible(w, r)
	case routeHFOllamaPullURL:
		b.handleRouterHFOllamaPullURL(w, r)
	case routeHFOllamaSharded:
		b.handleRouterHFOllamaSharded(w, r)
	case routeHFOllamaPS:
		b.handleRouterHFOllamaPS(w, r)
	case routeHFOllamaLoad:
		b.handleRouterHFOllamaLoad(w, r)
	case routeHFOllamaUnload:
		b.handleRouterHFOllamaUnload(w, r)
	case routeHFMemory:
		b.handleRouterHFMemory(w, r)
	case routeModelsLibrary:
		b.handleRouterModelsLibrary(w, r)
	}
}

func (b *Bridge) dispatchBridgeHTTPRoute(w http.ResponseWriter, r *http.Request, start time.Time) {
	b.enforceLocalEgress(r)
	if b.applyLocalRouteAndCloudPassthrough(w, r, start) {
		return
	}
	if b.cfg.LanPassthrough {
		target, ok := b.resolveUpstreamTarget("")
		if !ok {
			target = b.openaiURL.Host
		}
		hostHeader := ""
		if !ok {
			hostHeader = b.openaiURL.Host
		}
		b.proxyTransparent(w, r, target, hostHeader)
		return
	}
	if b.tryDispatchByHost(w, r, start) {
		return
	}
	b.dispatchBridgeProtocolRoute(w, r, start)
}

func (b *Bridge) dispatchBridgeProtocolRoute(w http.ResponseWriter, r *http.Request, start time.Time) {
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/models/"):
		b.handleSingleModelLookup(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/models/import"):
		b.proxyDevice(w, r, tiinyAPIHost, r.URL.Path, start)
	case r.URL.Path == "/manage/auth/login":
		b.handleAuthLogin(w, r)
	case r.URL.Path == "/manage/auth/connect":
		b.handleAuthConnect(w, r, start)
	case strings.HasPrefix(r.URL.Path, "/manage/auth/"):
		b.proxyDevice(w, r, "auth.api.tiiny.local", "/api/v1/"+strings.TrimPrefix(r.URL.Path, "/manage/auth/"), start)
	case strings.HasPrefix(r.URL.Path, "/manage/"):
		b.dispatchManagedBridgePath(w, r, start)
	default:
		b.dispatchModelProtocolRoute(w, r, start)
	}
}

func (b *Bridge) dispatchManagedBridgePath(w http.ResponseWriter, r *http.Request, start time.Time) {
	managedHosts := map[string]string{
		"/manage/wifi/":      "wifi.api.tiiny",
		"/manage/vault/":     "kb.tiiny.local",
		"/manage/connector/": "connector.api.tiiny",
		"/manage/agents/":    "agents.api.tiiny",
		"/manage/p8800/":     "p8800.api.tiiny",
	}
	for prefix, host := range managedHosts {
		if !strings.HasPrefix(r.URL.Path, prefix) {
			continue
		}
		trimmed := strings.TrimPrefix(r.URL.Path, prefix)
		path := "/" + trimmed
		if prefix == "/manage/wifi/" {
			path = "/api/v1/" + trimmed
		}
		b.proxyDevice(w, r, host, path, start)
		return
	}
	b.dispatchModelProtocolRoute(w, r, start)
}

func (b *Bridge) dispatchModelProtocolRoute(w http.ResponseWriter, r *http.Request, start time.Time) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/v1/"):
		b.proxyDevice(w, r, "", r.URL.Path, start)
	case r.URL.Path == "/device.json":
		b.proxyDeviceDiscovery(w, r, start)
	case strings.HasPrefix(r.URL.Path, "/anthropic/"):
		b.handleAnthropicRoute(w, r, strings.TrimPrefix(r.URL.Path, "/anthropic"), start)
	case strings.HasPrefix(r.URL.Path, "/ollama/"):
		b.proxyWithHost(w, r, b.ollamaURL, b.ollamaURL.Host, strings.TrimPrefix(r.URL.Path, "/ollama"), start)
	case r.URL.Path == "/v1/responses" && r.Method == http.MethodPost && b.cfg.ResponsesMode == "translate":
		b.handleResponsesViaChat(w, r, start)
	case r.URL.Path == "/v1/chat/completions" && r.Method == http.MethodPost &&
		b.cfg.WebTools && !b.cfg.OfflineMode && !strings.EqualFold(r.Header.Get("X-EGRESS"), "local"):
		b.handleChatWithWebTools(w, r, start)
	default:
		b.proxyOpenAI(w, r, start)
	}
}

func writeLongRunningBusy(w http.ResponseWriter, path string) {
	w.Header().Set("Retry-After", "10")
	if path == "/router/hf/ollama/pull" {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "pull_busy", "pull already in progress")
		return
	}
	writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "stream_limit", "too many open streams of this kind; close one and retry")
}
