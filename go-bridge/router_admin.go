package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const maxTPLinkFirmwareBytes = 8126464 // 0x7C0000
const tpLinkBootloaderBytes = 131584   // 0x20200

func runCmdTrimmed(name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func execCommandRestart() error {
	return exec.Command("/etc/init.d/tiiny-bridge", "restart").Run()
}

func (b *Bridge) handleRouterInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	releaseBytes, _ := os.ReadFile("/etc/openwrt_release")
	_, hasFirstboot := exec.LookPath("firstboot")
	_, hasSysupgrade := exec.LookPath("sysupgrade")
	_, hasMTD := exec.LookPath("mtd")

	writeJSON(w, http.StatusOK, map[string]any{
		"uname":          runCmdTrimmed("uname", "-a"),
		"uptime":         runCmdTrimmed("uptime"),
		"memory":         runCmdTrimmed("free", "-m"),
		"storage":        runCmdTrimmed("df", "-h", "/overlay", "/tmp"),
		"usb0":           runCmdTrimmed("ip", "addr", "show", "usb0"),
		"openwrt":        strings.TrimSpace(string(releaseBytes)),
		"has_firstboot":  hasFirstboot == nil,
		"has_sysupgrade": hasSysupgrade == nil,
		"has_mtd":        hasMTD == nil,
	})
}

func isValidModelID(s string) bool {
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '/' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func sanitizeShellValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '"' || r == '$' || r == '`' || r == '\\' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
}

func persistInitEnvVars(updates map[string]string) (bool, error) {
	const initPath = "/etc/init.d/tiiny-bridge"
	raw, err := os.ReadFile(initPath)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(raw), "\n")
	applied := 0
	for i, line := range lines {
		for k, v := range updates {
			if strings.HasPrefix(line, k+"=") {
				lines[i] = fmt.Sprintf(`%s="%s"`, k, sanitizeShellValue(v))
				applied++
				break
			}
		}
	}
	if applied == 0 {
		return false, fmt.Errorf("no matching keys found in %s", initPath)
	}
	return true, os.WriteFile(initPath, []byte(strings.Join(lines, "\n")), 0755)
}

func persistPinnedModelInit(model string) (bool, error) {
	return persistInitEnvVars(map[string]string{"TIINY_PINNED_MODEL": model})
}

func (b *Bridge) handleRouterAutoStart(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.state.mu.RLock()
		wd := b.state.watchdog
		pinned := b.cfg.PinnedModel
		b.state.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"pinned_model": pinned, "watchdog": wd})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		PinnedModel string `json:"pinned_model"`
		Persist     bool   `json:"persist"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	model := strings.TrimSpace(req.PinnedModel)
	if !isValidModelID(model) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid model ID characters"}`)))
		return
	}
	b.SetPinnedModel(model)
	persisted := false
	persistNote := ""
	if req.Persist {
		ok, err := persistPinnedModelInit(model)
		persisted = ok
		if err != nil {
			persistNote = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pinned_model": model,
		"persisted":    persisted,
		"persist_note": persistNote,
	})
}

func (b *Bridge) handleRouterDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	devs := b.discoverTiinyDevices(r.Context())
	b.state.mu.RLock()
	activeTr := b.state.activeTransport
	usbIP, wifiIP := b.cfg.DeviceIP, b.cfg.WifiIP
	b.state.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"active_transport": activeTr,
		"usb_ip":           usbIP,
		"wifi_ip":          wifiIP,
		"devices":          devs,
	})
}

func (b *Bridge) handleRouterDeviceSelect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IP        string `json:"ip"`
		Transport string `json:"transport"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.IP) == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Missing ip"}`)))
		return
	}
	tr := strings.TrimSpace(req.Transport)
	if tr == "" {
		tr = "usb"
	}
	if err := b.applyDiscoveredDevice(strings.TrimSpace(req.IP), tr); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected_ip": strings.TrimSpace(req.IP), "transport": tr})
}

func (b *Bridge) handleRouterTelegram(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":       b.cfg.TGToken != "",
			"token_set":     b.cfg.TGToken != "",
			"allowed_users": b.cfg.TGAllowedUsers,
			"model":         b.cfg.TGModel,
			"mode":          b.cfg.TGMode,
			"secret_set":       b.cfg.TGWebhookSecret != "",
			"bridge_token_set": b.cfg.BridgeToken != "",
			"offline_mode":     b.cfg.OfflineMode,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		BotToken      string `json:"bot_token"`
		AllowedUsers  string `json:"allowed_users"`
		Model         string `json:"model"`
		Mode          string `json:"mode"`
		WebhookSecret string `json:"webhook_secret"`
		BridgeToken   string `json:"bridge_token"`
		OfflineMode   *bool  `json:"offline_mode"`
		Restart       bool   `json:"restart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	updates := map[string]string{
		"TELEGRAM_ALLOWED_USERS": req.AllowedUsers,
		"TELEGRAM_MODEL":         req.Model,
	}
	if strings.TrimSpace(req.BotToken) != "" {
		updates["TELEGRAM_BOT_TOKEN"] = req.BotToken
	}
	if req.Mode == "polling" || req.Mode == "webhook" {
		updates["TELEGRAM_MODE"] = req.Mode
	}
	if strings.TrimSpace(req.WebhookSecret) != "" {
		updates["TELEGRAM_WEBHOOK_SECRET"] = req.WebhookSecret
	}
	if strings.TrimSpace(req.BridgeToken) != "" {
		updates["BRIDGE_AUTH_TOKEN"] = req.BridgeToken
	}
	if req.OfflineMode != nil {
		if *req.OfflineMode {
			updates["BRIDGE_OFFLINE"] = "true"
		} else {
			updates["BRIDGE_OFFLINE"] = "false"
		}
	}
	persisted, err := persistInitEnvVars(updates)
	note := ""
	if err != nil {
		note = err.Error()
	}
	if persisted && req.Restart {
		go func() {
			time.Sleep(500 * time.Millisecond)
			_ = exec.Command("/etc/init.d/tiiny-bridge", "restart").Run()
		}()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"persisted":    persisted,
		"persist_note": note,
		"restarting":   persisted && req.Restart,
	})
}

func (b *Bridge) handleRouterWifi(w http.ResponseWriter, r *http.Request) {
	_, hasWifi := exec.LookPath("wifi")
	_, hasUci := exec.LookPath("uci")
	hasWpad := false
	if _, err := os.Stat("/etc/init.d/wpad"); err == nil {
		hasWpad = true
	}
	installed := hasWifi == nil && hasUci == nil && hasWpad

	if r.Method == http.MethodGet {
		disabled := runCmdTrimmed("uci", "-q", "get", "wireless.radio0.disabled")
		writeJSON(w, http.StatusOK, map[string]any{
			"wifi_installed": installed,
			"enabled":        installed && disabled != "1",
			"radio0_state":   disabled,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !installed {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{
				"message": "Router Wi-Fi packages are not installed in this firmware build (rebuild with KEEP_WIFI=1).",
				"type":    "invalid_request_error",
				"code":    "wifi_not_installed",
			},
		})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	if req.Enabled {
		_ = exec.Command("uci", "set", "wireless.radio0.disabled=0").Run()
		_ = exec.Command("uci", "commit", "wireless").Run()
		_ = exec.Command("/etc/init.d/wpad", "enable").Run()
		_ = exec.Command("/etc/init.d/wpad", "start").Run()
		_ = exec.Command("wifi", "reload").Run()
	} else {
		_ = exec.Command("uci", "set", "wireless.radio0.disabled=1").Run()
		_ = exec.Command("uci", "commit", "wireless").Run()
		_ = exec.Command("wifi", "down").Run()
		_ = exec.Command("/etc/init.d/wpad", "stop").Run()
		_ = exec.Command("/etc/init.d/wpad", "disable").Run()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"wifi_installed": true,
		"enabled":        req.Enabled,
	})
}

func genWGKeyPair() (priv, pub string, err error) {
	pOut, err := exec.Command("wg", "genkey").Output()
	if err != nil {
		return "", "", err
	}
	priv = strings.TrimSpace(string(pOut))
	cmd := exec.Command("wg", "pubkey")
	cmd.Stdin = strings.NewReader(priv + "\n")
	pubOut, err := cmd.Output()
	if err != nil {
		return "", "", err
	}
	return priv, strings.TrimSpace(string(pubOut)), nil
}

func (b *Bridge) handleRouterVPN(w http.ResponseWriter, r *http.Request) {
	_, hasWG := exec.LookPath("wg")
	if r.Method == http.MethodGet {
		wgAddr := runCmdTrimmed("ip", "-4", "addr", "show", "wg0")
		wgShow := ""
		if hasWG == nil {
			wgShow = runCmdTrimmed("wg", "show")
		}
		pubBytes, _ := os.ReadFile("/etc/wireguard/router.pub")
		writeJSON(w, http.StatusOK, map[string]any{
			"wireguard_installed": hasWG == nil,
			"router_pubkey":       strings.TrimSpace(string(pubBytes)),
			"wg0_addr":            wgAddr,
			"wg_show":             wgShow,
			"tailscale_ip":        detectTailscaleIP(),
			"listen_addr":         b.cfg.ListenAddr,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if hasWG != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "wireguard-tools (wg) not installed"}})
		return
	}
	var req struct {
		Action       string `json:"action"`
		Address      string `json:"address"`
		ListenPort   int    `json:"listen_port"`
		PeerName     string `json:"peer_name"`
		ClientPubKey string `json:"client_pubkey"`
		AllowedIP    string `json:"allowed_ip"`
		Endpoint     string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch req.Action {
	case "setup_server":
		addr := strings.TrimSpace(req.Address)
		if addr == "" {
			addr = "10.66.66.1/24"
		}
		port := req.ListenPort
		if port <= 0 {
			port = 51820
		}
		_ = os.MkdirAll("/etc/wireguard", 0700)
		privBytes, pErr := os.ReadFile("/etc/wireguard/router.key")
		pubBytes, pubErr := os.ReadFile("/etc/wireguard/router.pub")
		priv, pub := strings.TrimSpace(string(privBytes)), strings.TrimSpace(string(pubBytes))
		if pErr != nil || pubErr != nil || priv == "" {
			var gErr error
			priv, pub, gErr = genWGKeyPair()
			if gErr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": gErr.Error()})
				return
			}
			_ = os.WriteFile("/etc/wireguard/router.key", []byte(priv+"\n"), 0600)
			_ = os.WriteFile("/etc/wireguard/router.pub", []byte(pub+"\n"), 0644)
		}
		_ = exec.Command("uci", "set", "network.wg0=interface").Run()
		_ = exec.Command("uci", "set", "network.wg0.proto=wireguard").Run()
		_ = exec.Command("uci", "set", "network.wg0.private_key="+priv).Run()
		_ = exec.Command("uci", "set", fmt.Sprintf("network.wg0.listen_port=%d", port)).Run()
		_ = exec.Command("uci", "delete", "network.wg0.addresses").Run()
		_ = exec.Command("uci", "add_list", "network.wg0.addresses="+addr).Run()
		_ = exec.Command("uci", "commit", "network").Run()
		_ = exec.Command("uci", "add_list", "firewall.@zone[0].network=wg0").Run()
		_ = exec.Command("uci", "set", "firewall.allow_wg=rule").Run()
		_ = exec.Command("uci", "set", "firewall.allow_wg.name=Allow-WireGuard").Run()
		_ = exec.Command("uci", "set", "firewall.allow_wg.src=wan").Run()
		_ = exec.Command("uci", "set", fmt.Sprintf("firewall.allow_wg.dest_port=%d", port)).Run()
		_ = exec.Command("uci", "set", "firewall.allow_wg.proto=udp").Run()
		_ = exec.Command("uci", "set", "firewall.allow_wg.target=ACCEPT").Run()
		_ = exec.Command("uci", "commit", "firewall").Run()
		_ = exec.Command("/etc/init.d/network", "reload").Run()
		_ = exec.Command("/etc/init.d/firewall", "reload").Run()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr, "listen_port": port, "router_pubkey": pub})

	case "add_peer":
		clientPriv := ""
		clientPub := strings.TrimSpace(req.ClientPubKey)
		if clientPub == "" {
			var gErr error
			clientPriv, clientPub, gErr = genWGKeyPair()
			if gErr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": gErr.Error()})
				return
			}
		}
		allowedIP := strings.TrimSpace(req.AllowedIP)
		if allowedIP == "" {
			allowedIP = "10.66.66.2/32"
		}
		desc := sanitizeShellValue(req.PeerName)
		if desc == "" {
			desc = "remote-client"
		}
		sec := runCmdTrimmed("uci", "add", "network", "wireguard_wg0")
		if sec != "" {
			_ = exec.Command("uci", "set", "network."+sec+".description="+desc).Run()
			_ = exec.Command("uci", "set", "network."+sec+".public_key="+clientPub).Run()
			_ = exec.Command("uci", "set", "network."+sec+".route_allowed_ips=1").Run()
			_ = exec.Command("uci", "add_list", "network."+sec+".allowed_ips="+allowedIP).Run()
			_ = exec.Command("uci", "commit", "network").Run()
			_ = exec.Command("/etc/init.d/network", "reload").Run()
		}
		routerPubBytes, _ := os.ReadFile("/etc/wireguard/router.pub")
		routerPub := strings.TrimSpace(string(routerPubBytes))
		ep := strings.TrimSpace(req.Endpoint)
		if ep == "" {
			ep = b.cfg.DynDNSDomain
		}
		if ep == "" {
			ep = "<YOUR_PUBLIC_IP_OR_DYNDNS>"
		}
		privLine := "<YOUR_CLIENT_PRIVATE_KEY>"
		if clientPriv != "" {
			privLine = clientPriv
		}
		conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:51820\nAllowedIPs = 10.66.66.0/24, 192.168.1.0/24\nPersistentKeepalive = 25\n",
			privLine, allowedIP, routerPub, ep)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "client_pubkey": clientPub, "allowed_ip": allowedIP, "client_conf": conf})

	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (b *Bridge) handleRouterSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"idle_unload_minutes": b.cfg.IdleUnloadMinutes,
			"max_output_tokens":   b.cfg.MaxOutputTokens,
			"max_context_chars":   b.cfg.MaxContextChars,
			"default_model":       b.cfg.DefaultModel,
			"responses_mode":      b.cfg.ResponsesMode,
			"web_tools":           b.cfg.WebTools,
			"tiinyos_compat":      b.cfg.TiinyOSCompat,
			"lan_passthrough":     b.cfg.LanPassthrough,
			"offline_mode":        b.cfg.OfflineMode,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IdleUnloadMinutes int    `json:"idle_unload_minutes"`
		MaxOutputTokens   int    `json:"max_output_tokens"`
		MaxContextChars   int    `json:"max_context_chars"`
		DefaultModel      string `json:"default_model"`
		ResponsesMode     string `json:"responses_mode"`
		WebTools          bool   `json:"web_tools"`
		TiinyOSCompat     bool   `json:"tiinyos_compat"`
		LanPassthrough    bool   `json:"lan_passthrough"`
		OfflineMode       bool   `json:"offline_mode"`
		Restart           bool   `json:"restart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	b.cfg.IdleUnloadMinutes = req.IdleUnloadMinutes
	b.cfg.MaxOutputTokens = req.MaxOutputTokens
	b.cfg.MaxContextChars = req.MaxContextChars
	b.cfg.DefaultModel = strings.TrimSpace(req.DefaultModel)
	if req.ResponsesMode == "translate" || req.ResponsesMode == "passthrough" {
		b.cfg.ResponsesMode = req.ResponsesMode
	}
	b.cfg.WebTools = req.WebTools
	b.cfg.TiinyOSCompat = req.TiinyOSCompat
	b.cfg.LanPassthrough = req.LanPassthrough
	b.cfg.OfflineMode = req.OfflineMode

	boolStr := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	persisted, pErr := persistInitEnvVars(map[string]string{
		"TIINY_IDLE_UNLOAD_MINUTES": fmt.Sprintf("%d", req.IdleUnloadMinutes),
		"TIINY_MAX_OUTPUT_TOKENS":   fmt.Sprintf("%d", req.MaxOutputTokens),
		"TIINY_MAX_CONTEXT_CHARS":   fmt.Sprintf("%d", req.MaxContextChars),
		"TIINY_DEFAULT_MODEL":       req.DefaultModel,
		"TIINY_WEB_TOOLS":           boolStr(req.WebTools),
		"TIINYOS_COMPAT":            boolStr(req.TiinyOSCompat),
		"BRIDGE_LAN_PASSTHROUGH":    boolStr(req.LanPassthrough),
		"BRIDGE_OFFLINE":            boolStr(req.OfflineMode),
	})
	note := ""
	if pErr != nil {
		note = pErr.Error()
	}
	if persisted && req.Restart {
		go func() {
			time.Sleep(500 * time.Millisecond)
			_ = exec.Command("/etc/init.d/tiiny-bridge", "restart").Run()
		}()
	}
	writeJSON(w, http.StatusOK, map[string]any{"persisted": persisted, "persist_note": note, "restarting": persisted && req.Restart})
}

func (b *Bridge) handleWebAppPortProxy(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/webapp/")
	portStr, subPath, hasSlash := strings.Cut(rest, "/")
	port := 0
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil || port < 1 || port > 65535 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_port","message":"Use /webapp/<port>/..."}`)))
		return
	}
	active := b.activeDeviceURL()
	if active == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"device_unconfigured","message":"No Tiiny device active"}`)))
		return
	}
	if !hasSlash {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	r.URL.Path = "/" + subPath
	b.proxyTransparent(w, r, fmt.Sprintf("%s:%d", active.Hostname(), port), "")
}

func (b *Bridge) handleRouterSelfTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	type checkItem struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	var checks []checkItem
	active := b.activeDeviceURL()
	usbIP := ""
	if active != nil {
		usbIP = active.Hostname()
	}
	usbOK := b.probeDeviceURL(r.Context(), active)
	checks = append(checks, checkItem{Name: "tiiny_link", OK: usbOK, Detail: "active=" + usbIP})
	tokOK := b.auth.Get() != ""
	checks = append(checks, checkItem{Name: "tiiny_auth_token", OK: tokOK, Detail: map[bool]string{true: "token loaded", false: "login on Auth & Token tab"}[tokOK]})

	npuOK := false
	runningDetail := "not checked"
	if active != nil && tokOK {
		c, raw, err := b.callDevice(r.Context(), active, http.MethodGet, "/api/v1/models/running", active.Host, nil)
		npuOK = err == nil && c < 400
		if npuOK {
			runningDetail = strings.TrimSpace(string(raw))
		} else {
			runningDetail = fmt.Sprintf("http=%d err=%v", c, err)
		}
	}
	checks = append(checks, checkItem{Name: "npu_running_models", OK: npuOK, Detail: runningDetail})
	_, hasWG := exec.LookPath("wg")
	checks = append(checks, checkItem{Name: "wireguard_cli", OK: hasWG == nil, Detail: map[bool]string{true: "installed", false: "not installed"}[hasWG == nil]})
	checks = append(checks, checkItem{Name: "router_memory", OK: true, Detail: runCmdTrimmed("free", "-m")})

	writeJSON(w, http.StatusOK, map[string]any{"checks": checks})
}

func (b *Bridge) handleRouterFactoryReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Confirm != "RESET" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Send {\"confirm\":\"RESET\"} to perform factory reset"}`)))
		return
	}
	if _, err := exec.LookPath("firstboot"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"firstboot binary not found (not running on OpenWrt)"}`)))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":  "accepted",
		"message": "Factory reset initiated (firstboot -y && reboot). Router will reboot shortly.",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sh", "-c", "firstboot -y && reboot").Run()
	}()
}

func streamUploadedFile(r *http.Request, destPath string, maxBytes int64) (string, int64, error) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return "", 0, fmt.Errorf("invalid multipart upload: %w", err)
	}
	file, header, err := r.FormFile("firmware")
	if err != nil {
		return "", 0, fmt.Errorf("missing 'firmware' form field: %w", err)
	}
	defer file.Close()

	out, err := os.Create(destPath)
	if err != nil {
		return "", 0, err
	}
	defer out.Close()

	n, err := io.Copy(out, io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n == 0 || n > maxBytes {
		_ = os.Remove(destPath)
		return "", 0, fmt.Errorf("firmware size %d bytes is out of valid range (1..%d)", n, maxBytes)
	}
	return header.Filename, n, nil
}

func (b *Bridge) handleRouterUploadSysupgrade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Confirm-Restore") != "yes" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Set X-Confirm-Restore: yes header"}`)))
		return
	}
	if _, err := exec.LookPath("sysupgrade"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"sysupgrade binary not found (not running on OpenWrt)"}`)))
		return
	}

	const tmpPath = "/tmp/sysupgrade.bin"
	name, n, err := streamUploadedFile(r, tmpPath, 16<<20)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": name,
		"bytes":    n,
		"message":  "Running sysupgrade -n /tmp/sysupgrade.bin. Do not power off the router!",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sysupgrade", "-n", tmpPath).Run()
	}()
}

func (b *Bridge) handleRouterUploadTPLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Confirm-Restore") != "yes" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"confirmation_required","message":"Set X-Confirm-Restore: yes header"}`)))
		return
	}
	if _, err := exec.LookPath("mtd"); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write(normalizeErrorBytes(http.StatusNotImplemented, []byte(`{"error":"unsupported","message":"mtd binary not found (not running on OpenWrt)"}`)))
		return
	}

	const rawPath = "/tmp/tplink-upload.bin"
	const flashPath = "/tmp/tplink-stripped.bin"
	name, n, err := streamUploadedFile(r, rawPath, 16<<20)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
		return
	}

	needStrip := strings.Contains(strings.ToLower(name), "boot") || n > maxTPLinkFirmwareBytes
	targetPath := rawPath
	finalSize := n
	if needStrip {
		if err := stripBootloaderHeader(rawPath, flashPath, tpLinkBootloaderBytes); err != nil {
			_ = os.Remove(rawPath)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(err.Error())))
			return
		}
		_ = os.Remove(rawPath)
		targetPath = flashPath
		finalSize = n - tpLinkBootloaderBytes
	}

	if finalSize <= 0 || finalSize > maxTPLinkFirmwareBytes {
		_ = os.Remove(targetPath)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(fmt.Sprintf("final firmware size %d exceeds 0x7C0000 (%d bytes)", finalSize, maxTPLinkFirmwareBytes))))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": name,
		"stripped": needStrip,
		"bytes":    finalSize,
		"message":  "Running mtd -r write firmware. Do not power off the router!",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("mtd", "-r", "write", targetPath, "firmware").Run()
	}()
}

func stripBootloaderHeader(srcPath, dstPath string, skipBytes int64) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	if _, err := in.Seek(skipBytes, io.SeekStart); err != nil {
		return err
	}
	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func (b *Bridge) handleRouterHFSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if b.cfg.OfflineMode {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "Bridge is in --offline mode; disable offline mode in Settings to search HuggingFace.", "type": "invalid_request_error", "code": "offline_mode"}})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		q = "tiiny"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	hfURL := "https://huggingface.co/api/models?search=" + url.QueryEscape(q) + "&limit=15&sort=downloads&direction=-1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_request_error"}})
		return
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_unreachable"}})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 400 {
		writeJSON(w, resp.StatusCode, map[string]any{"error": map[string]any{"message": string(raw), "type": "server_error", "code": "hf_http_error"}})
		return
	}
	var models []map[string]any
	if err := json.Unmarshal(raw, &models); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "invalid HuggingFace JSON", "type": "server_error", "code": "hf_parse_error"}})
		return
	}
	compact := make([]map[string]any, 0, len(models))
	for _, m := range models {
		compact = append(compact, map[string]any{
			"id":           m["id"],
			"downloads":    m["downloads"],
			"likes":        m["likes"],
			"pipeline_tag": m["pipeline_tag"],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"query": q, "models": compact})
}

func (b *Bridge) handleRouterHFFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if b.cfg.OfflineMode {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "Bridge is in --offline mode; disable offline mode in Settings to inspect HuggingFace repos.", "type": "invalid_request_error", "code": "offline_mode"}})
		return
	}
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if repo == "" || !strings.Contains(repo, "/") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "repo query parameter must be owner/name", "type": "invalid_request_error", "code": "invalid_repo"}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	parts := strings.Split(repo, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	escapedRepo := strings.Join(parts, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://huggingface.co/api/models/"+escapedRepo, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_request_error"}})
		return
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_unreachable"}})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 400 {
		writeJSON(w, resp.StatusCode, map[string]any{"error": map[string]any{"message": string(raw), "type": "server_error", "code": "hf_http_error"}})
		return
	}
	var parsed struct {
		Siblings []struct {
			RFilename string `json:"rfilename"`
		} `json:"siblings"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "invalid HuggingFace JSON", "type": "server_error", "code": "hf_parse_error"}})
		return
	}
	files := make([]map[string]string, 0, len(parsed.Siblings))
	for _, s := range parsed.Siblings {
		if s.RFilename == "" {
			continue
		}
		files = append(files, map[string]string{
			"name":         s.RFilename,
			"download_url": "https://huggingface.co/" + repo + "/resolve/main/" + s.RFilename,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"repo": repo, "files": files})
}


