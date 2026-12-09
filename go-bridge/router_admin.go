package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const maxTPLinkFirmwareBytes = 8126464 // 0x7C0000
const tpLinkBootloaderBytes = 131584   // 0x20200

type routerVPNRequest struct {
	Action       string `json:"action"`
	Address      string `json:"address"`
	ListenPort   int    `json:"listen_port"`
	PeerName     string `json:"peer_name"`
	ClientPubKey string `json:"client_pubkey"`
	AllowedIP    string `json:"allowed_ip"`
	Endpoint     string `json:"endpoint"`
}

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

var secretEnvKeys = map[string]bool{
	"TIINY_API_KEY":           true,
	"TIINY_PASSWORD":          true,
	"BRIDGE_AUTH_TOKEN":       true,
	"BRIDGE_CLIENT_TOKENS":    true,
	"BRIDGE_KIOSK_TOKEN":      true,
	"TELEGRAM_BOT_TOKEN":      true,
	"TELEGRAM_WEBHOOK_SECRET": true,
	"DYNDNS_TOKEN":            true,
	"OPENWEBUI_EMAIL":         true,
	"OPENWEBUI_PASSWORD":      true,
	"CLOUD_OPENAI_API_KEY":    true,
	"CLOUD_ANTHROPIC_API_KEY": true,
}

func persistSecretsEnvFile(updates map[string]string) error {
	const secretsPath = "/etc/tiiny-bridge/secrets.env"
	if err := os.MkdirAll("/etc/tiiny-bridge", 0700); err != nil {
		return err
	}
	existing := map[string]string{}
	if raw, err := os.ReadFile(secretsPath); err == nil {
		for _, ln := range strings.Split(string(raw), "\n") {
			if kv := strings.SplitN(strings.TrimSpace(ln), "=", 2); len(kv) == 2 && kv[0] != "" {
				existing[kv[0]] = kv[1]
			}
		}
	}
	for k, v := range updates {
		existing[k] = fmt.Sprintf(`"%s"`, sanitizeShellValue(v))
	}
	var lines []string
	for k, v := range existing {
		lines = append(lines, k+"="+v)
	}
	return os.WriteFile(secretsPath, []byte(strings.Join(lines, "\n")+"\n"), 0600)
}

func persistInitEnvVars(updates map[string]string) (bool, error) {
	secretUpdates := map[string]string{}
	initUpdates := map[string]string{}
	for k, v := range updates {
		if secretEnvKeys[k] {
			secretUpdates[k] = v
		} else {
			initUpdates[k] = v
		}
	}
	if len(secretUpdates) > 0 {
		if err := persistSecretsEnvFile(secretUpdates); err != nil {
			return false, err
		}
		if len(initUpdates) == 0 {
			return true, nil
		}
	}
	const initPath = "/etc/init.d/tiiny-bridge"
	raw, err := os.ReadFile(initPath)
	if err != nil {
		return len(secretUpdates) > 0, err
	}
	lines := strings.Split(string(raw), "\n")
	applied := 0
	for i, line := range lines {
		for k, v := range initUpdates {
			if strings.HasPrefix(line, k+"=") {
				lines[i] = fmt.Sprintf(`%s="%s"`, k, sanitizeShellValue(v))
				applied++
				break
			}
		}
	}
	if applied == 0 && len(secretUpdates) == 0 {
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
			"enabled":          b.cfg.TGToken != "",
			"token_set":        b.cfg.TGToken != "",
			"allowed_users":    b.cfg.TGAllowedUsers,
			"model":            b.cfg.TGModel,
			"mode":             b.cfg.TGMode,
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
		b.goSafe("telegram-settings-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = exec.Command("/etc/init.d/tiiny-bridge", "restart").Run()
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"persisted":    persisted,
		"persist_note": note,
		"restarting":   persisted && req.Restart,
	})
}

func runUCISteps(steps ...[]string) error {
	for _, args := range steps {
		if len(args) == 0 {
			continue
		}
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			_ = exec.Command("uci", "revert", "wireless").Run()
			return fmt.Errorf("%s failed: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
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
	var steps [][]string
	if req.Enabled {
		steps = [][]string{
			{"uci", "set", "wireless.radio0.disabled=0"},
			{"uci", "commit", "wireless"},
			{"/etc/init.d/wpad", "enable"},
			{"/etc/init.d/wpad", "start"},
			{"wifi", "reload"},
		}
	} else {
		steps = [][]string{
			{"uci", "set", "wireless.radio0.disabled=1"},
			{"uci", "commit", "wireless"},
			{"wifi", "down"},
			{"/etc/init.d/wpad", "stop"},
			{"/etc/init.d/wpad", "disable"},
		}
	}
	if err := runUCISteps(steps...); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "wifi_uci_failed"},
		})
		return
	}
	disabled := runCmdTrimmed("uci", "-q", "get", "wireless.radio0.disabled")
	writeJSON(w, http.StatusOK, map[string]any{
		"wifi_installed": true,
		"enabled":        disabled != "1",
		"radio0_state":   disabled,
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
		w.Header().Set("Allow", "GET, POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	if hasWG != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "wireguard_unavailable", "wireguard-tools (wg) not installed")
		return
	}
	var req routerVPNRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid request body")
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
				writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_keygen_failed", gErr.Error())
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
		if code, message := validateWireGuardPeerRequest(req); code != "" {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", code, message)
			return
		}
		clientPriv := ""
		clientPub := strings.TrimSpace(req.ClientPubKey)
		if clientPub == "" {
			var gErr error
			clientPriv, clientPub, gErr = genWGKeyPair()
			if gErr != nil {
				writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_keygen_failed", gErr.Error())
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
		_, uciErr := exec.LookPath("uci")
		if uciErr == nil {
			sec := runCmdTrimmed("uci", "add", "network", "wireguard_wg0")
			if sec != "" {
				_ = exec.Command("uci", "set", "network."+sec+".description="+desc).Run()
				_ = exec.Command("uci", "set", "network."+sec+".public_key="+clientPub).Run()
				_ = exec.Command("uci", "set", "network."+sec+".route_allowed_ips=1").Run()
				_ = exec.Command("uci", "add_list", "network."+sec+".allowed_ips="+allowedIP).Run()
				_ = exec.Command("uci", "commit", "network").Run()
				_ = exec.Command("/etc/init.d/network", "reload").Run()
			}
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
		wgPort := ""
		if uciErr == nil {
			wgPort = runCmdTrimmed("uci", "-q", "get", "network.wg0.listen_port")
		}
		if wgPort == "" {
			wgPort = "51820"
		}
		allowedList := []string{}
		if uciErr == nil {
			if wgAddr := runCmdTrimmed("uci", "-q", "get", "network.wg0.addresses"); wgAddr != "" {
				if ip, ipNet, pErr := net.ParseCIDR(strings.Fields(wgAddr)[0]); pErr == nil {
					_ = ip
					allowedList = append(allowedList, ipNet.String())
				}
			}
		}
		if len(allowedList) == 0 {
			if ip, _, pErr := net.ParseCIDR(allowedIP); pErr == nil {
				if v4 := ip.To4(); v4 != nil {
					allowedList = append(allowedList, fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2]))
				}
			}
		}
		if uciErr == nil {
			if lanIP := runCmdTrimmed("uci", "-q", "get", "network.lan.ipaddr"); lanIP != "" {
				if ip := net.ParseIP(lanIP).To4(); ip != nil {
					allowedList = append(allowedList, fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2]))
				}
			}
		}
		allowedCSV := strings.Join(allowedList, ", ")
		if allowedCSV == "" {
			allowedCSV = "0.0.0.0/0"
		}
		conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:%s\nAllowedIPs = %s\nPersistentKeepalive = 25\n",
			privLine, allowedIP, routerPub, ep, wgPort, allowedCSV)
		qrSVG := encodeQRSvg(conf)
		respData := map[string]any{"ok": true, "client_pubkey": clientPub, "allowed_ip": allowedIP, "client_conf": conf, "qr_svg": qrSVG}
		if qrSVG == "" {
			respData["qr_error"] = "config too long for QR — download .conf"
		}
		writeJSON(w, http.StatusOK, respData)

	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_vpn_action", "unsupported VPN action")
	}
}

func validateWireGuardPeerRequest(req routerVPNRequest) (string, string) {
	if strings.ContainsAny(req.PeerName, "\n\r'") {
		return "invalid_peer_name", "peer_name contains invalid control characters"
	}
	if strings.ContainsAny(req.Endpoint, "\n\r'") {
		return "invalid_endpoint", "endpoint contains invalid control characters"
	}
	clientPubKey := strings.TrimSpace(req.ClientPubKey)
	if clientPubKey != "" {
		decoded, err := base64.StdEncoding.DecodeString(clientPubKey)
		if err != nil || len(decoded) != 32 || strings.ContainsAny(req.ClientPubKey, "\n\r'") {
			return "invalid_client_pubkey", "client_pubkey must be standard base64 encoding of exactly 32 bytes"
		}
	}
	allowedIP := strings.TrimSpace(req.AllowedIP)
	if allowedIP != "" {
		if _, err := netip.ParsePrefix(allowedIP); err != nil || strings.ContainsAny(req.AllowedIP, "\n\r'") {
			return "invalid_allowed_ip", "allowed_ip must be a valid IP prefix"
		}
	}
	return "", ""
}

func (b *Bridge) handleRouterSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"idle_unload_minutes": b.cfg.IdleUnloadMinutes,
			"max_output_tokens":   b.cfg.MaxOutputTokens,
			"max_context_chars":   b.cfg.MaxContextChars,
			"default_model":       b.cfg.DefaultModel,
			"helper_model":        b.cfg.HelperModel,
			"client_tokens_set":   b.cfg.ClientTokens != "",
			"kiosk_token_set":     b.cfg.KioskToken != "",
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
		HelperModel       string `json:"helper_model"`
		ClientTokens      string `json:"client_tokens"`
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
	b.cfg.HelperModel = strings.TrimSpace(req.HelperModel)
	if strings.TrimSpace(req.ClientTokens) != "" {
		b.cfg.ClientTokens = strings.TrimSpace(req.ClientTokens)
		globalClientTokens = b.cfg.ClientTokens
	}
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
	envMap := map[string]string{
		"TIINY_IDLE_UNLOAD_MINUTES": fmt.Sprintf("%d", req.IdleUnloadMinutes),
		"TIINY_MAX_OUTPUT_TOKENS":   fmt.Sprintf("%d", req.MaxOutputTokens),
		"TIINY_MAX_CONTEXT_CHARS":   fmt.Sprintf("%d", req.MaxContextChars),
		"TIINY_DEFAULT_MODEL":       req.DefaultModel,
		"TIINY_HELPER_MODEL":        req.HelperModel,
		"TIINY_WEB_TOOLS":           boolStr(req.WebTools),
		"TIINYOS_COMPAT":            boolStr(req.TiinyOSCompat),
		"BRIDGE_LAN_PASSTHROUGH":    boolStr(req.LanPassthrough),
		"BRIDGE_OFFLINE":            boolStr(req.OfflineMode),
	}
	if strings.TrimSpace(req.ClientTokens) != "" {
		envMap["BRIDGE_CLIENT_TOKENS"] = strings.TrimSpace(req.ClientTokens)
	}
	persisted, pErr := persistInitEnvVars(envMap)
	note := ""
	if pErr != nil {
		note = pErr.Error()
	}
	if persisted && req.Restart {
		b.goSafe("router-settings-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = exec.Command("/etc/init.d/tiiny-bridge", "restart").Run()
		})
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
	if port == 9891 || fmt.Sprintf("%d", port) == b.ollamaPort() {
		recordAudit(r, "openwebui_proxy_block", "denied", r.URL.Path)
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{
				"message": "OpenWebUI (:9891) is a private backend of the bridge",
				"type":    "permission_error",
				"code":    "openwebui_private",
			},
		})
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

	writeJSON(w, http.StatusOK, map[string]any{"checks": checks, "components": b.componentHealthSnapshot()})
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
	b.goSafe("factory-reset", func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sh", "-c", "firstboot -y && reboot").Run()
	})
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
	b.goSafe("sysupgrade", func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("sysupgrade", "-n", tmpPath).Run()
	})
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
	b.goSafe("tplink-flash", func() {
		time.Sleep(500 * time.Millisecond)
		_ = exec.Command("mtd", "-r", "write", targetPath, "firmware").Run()
	})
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
	client := newFixedHostHTTPClient(15*time.Second, "huggingface.co")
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
	client := newFixedHostHTTPClient(15*time.Second, "huggingface.co")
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

type clientModelProfile struct {
	ContextWindow    int    `json:"context_window"`
	AutoCompactLimit int    `json:"auto_compact_token_limit"`
	ToolOutputLimit  int    `json:"tool_output_token_limit"`
	ReasoningEffort  string `json:"reasoning_effort"`
	ReasoningSummary string `json:"reasoning_summary"`
	MaxOutputTokens  int    `json:"max_output_tokens"`
	Params           string `json:"params,omitempty"`
	Thinking         bool   `json:"thinking_supported"`
}

func (b *Bridge) lookupLiveModelMetadata(ctx context.Context, requestedModel string) (string, clientModelProfile) {
	prof := clientModelProfile{
		ContextWindow:   b.cfg.MaxContextChars / 4,
		ToolOutputLimit: 3500,
		MaxOutputTokens: b.cfg.MaxOutputTokens,
	}
	if prof.ContextWindow <= 0 {
		prof.ContextWindow = 131072
	}
	if prof.MaxOutputTokens <= 0 {
		prof.MaxOutputTokens = 4096
	}

	model := strings.TrimSpace(requestedModel)
	base := b.activeDeviceURL()
	if base != nil {
		if code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/models", base.Host, nil); err == nil && code < 400 {
			var parsed struct {
				Data []map[string]any `json:"data"`
			}
			if json.Unmarshal(raw, &parsed) == nil && len(parsed.Data) > 0 {
				var chosen map[string]any
				// 1. Exact match if requested
				if model != "" {
					for _, item := range parsed.Data {
						id, _ := item["fullname"].(string)
						if id == "" {
							id, _ = item["name"].(string)
						}
						if id == model {
							chosen = item
							break
						}
					}
				}
				// 2. Otherwise prefer running model, then first chat/text model
				if chosen == nil && model == "" {
					for _, item := range parsed.Data {
						if st, _ := item["status"].(string); st == "running" {
							chosen = item
							break
						}
					}
					if chosen == nil {
						for _, item := range parsed.Data {
							tp, _ := item["type"].(string)
							if strings.Contains(strings.ToLower(tp), "text generation") || strings.Contains(strings.ToLower(tp), "image-text") {
								chosen = item
								break
							}
						}
					}
					if chosen == nil {
						chosen = parsed.Data[0]
					}
					if id, _ := chosen["fullname"].(string); id != "" {
						model = id
					} else if id, _ := chosen["name"].(string); id != "" {
						model = id
					}
				}
				if chosen != nil {
					for _, k := range []string{"context_window", "context_length", "max_context_length", "max_model_len"} {
						if v := int(int64FromAny(chosen[k])); v > 0 {
							prof.ContextWindow = v
							break
						}
					}
					prof.Params, _ = chosen["params"].(string)
					if th, ok := chosen["thinking"].(map[string]any); ok {
						prof.Thinking, _ = th["supported"].(bool)
						if defLvl, _ := th["default_level"].(string); defLvl != "" {
							prof.ReasoningEffort = defLvl
						}
					}
					if prof.ReasoningEffort == "" {
						if lvls, ok := chosen["reasoning_levels"].([]any); ok && len(lvls) > 0 {
							if s, ok := lvls[len(lvls)-1].(string); ok {
								prof.ReasoningEffort = s
							}
						}
					}
				}
			}
		}
	}

	if model == "" {
		model = b.cfg.DefaultModel
	}
	if prof.ReasoningEffort == "" {
		if prof.Thinking {
			prof.ReasoningEffort = "high"
		} else {
			prof.ReasoningEffort = "medium"
		}
	}
	prof.ReasoningSummary = "concise"
	prof.AutoCompactLimit = (prof.ContextWindow * 68) / 100
	return model, prof
}

type clientConfigOptions struct {
	Client           string `json:"client"`
	Model            string `json:"model"`
	ContextWindow    int    `json:"context_window"`
	AutoCompactLimit int    `json:"auto_compact_token_limit"`
	ToolOutputLimit  int    `json:"tool_output_token_limit"`
	ReasoningEffort  string `json:"reasoning_effort"`
	ReasoningSummary string `json:"reasoning_summary"`
	ApprovalPolicy   string `json:"approval_policy"`
	SandboxMode      string `json:"sandbox_mode"`
	ProviderID       string `json:"provider_id"`
	ProviderName     string `json:"provider_name"`
	EnvKey           string `json:"env_key"`
	WireAPI          string `json:"wire_api"`
	TrustedProjects  string `json:"trusted_projects"`
	IncludeMCP       *bool  `json:"include_mcp"`
	NetworkAccess    *bool  `json:"network_access"`
}

func (b *Bridge) handleRouterClientConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var opts clientConfigOptions
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&opts)
	}
	q := r.URL.Query()
	pickStr := func(cur, qKey, fallback string) string {
		if strings.TrimSpace(cur) != "" {
			return strings.TrimSpace(cur)
		}
		if v := strings.TrimSpace(q.Get(qKey)); v != "" {
			return v
		}
		return fallback
	}
	pickInt := func(cur int, qKey string, fallback int) int {
		if cur > 0 {
			return cur
		}
		if v := strings.TrimSpace(q.Get(qKey)); v != "" {
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
				return n
			}
		}
		return fallback
	}

	client := strings.ToLower(pickStr(opts.Client, "client", "codex"))
	requestedModel := pickStr(opts.Model, "model", b.cfg.DefaultModel)
	model, prof := b.lookupLiveModelMetadata(r.Context(), requestedModel)

	prof.ContextWindow = pickInt(opts.ContextWindow, "context_window", prof.ContextWindow)
	prof.AutoCompactLimit = pickInt(opts.AutoCompactLimit, "auto_compact_limit", (prof.ContextWindow*68)/100)
	prof.ToolOutputLimit = pickInt(opts.ToolOutputLimit, "tool_output_limit", prof.ToolOutputLimit)
	prof.ReasoningEffort = pickStr(opts.ReasoningEffort, "reasoning_effort", prof.ReasoningEffort)
	prof.ReasoningSummary = pickStr(opts.ReasoningSummary, "reasoning_summary", prof.ReasoningSummary)

	defaultProvID := "tiiny"
	defaultProvName := "Tiiny NPU (" + model + ")"
	if strings.HasPrefix(model, "hf.co/") {
		defaultProvName = "Tiiny HF-GGUF (" + strings.TrimPrefix(model, "hf.co/") + ")"
	}
	defaultWireAPI := "responses"
	openAIPath := "/v1"
	approvalPolicy := pickStr(opts.ApprovalPolicy, "approval_policy", "")
	sandboxMode := pickStr(opts.SandboxMode, "sandbox_mode", "")
	providerID := pickStr(opts.ProviderID, "provider_id", defaultProvID)
	providerName := pickStr(opts.ProviderName, "provider_name", defaultProvName)
	defaultEnvKey := ""
	if b.cfg.BridgeToken != "" || b.cfg.ClientTokens != "" {
		defaultEnvKey = "TIINY_API_KEY"
	}
	envKey := pickStr(opts.EnvKey, "env_key", defaultEnvKey)
	wireAPI := pickStr(opts.WireAPI, "wire_api", defaultWireAPI)
	trustedProjects := pickStr(opts.TrustedProjects, "trusted_projects", "")
	includeMCP := true
	if opts.IncludeMCP != nil {
		includeMCP = *opts.IncludeMCP
	} else if q.Get("include_mcp") == "false" {
		includeMCP = false
	}
	netAccess := true
	if opts.NetworkAccess != nil {
		netAccess = *opts.NetworkAccess
	} else if q.Get("network_access") == "false" {
		netAccess = false
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		_, port, _ := net.SplitHostPort(b.cfg.ListenAddr)
		if port == "" {
			port = "11435"
		}
		localHost := "127.0.0.1"
		for _, ip := range localCertIPs() {
			if !ip.IsLoopback() {
				localHost = ip.String()
				break
			}
		}
		host = net.JoinHostPort(localHost, port)
	}
	baseOrigin := scheme + "://" + host

	var filename, cfgText string
	switch client {
	case "codex":
		filename = "config.toml"
		mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
		fastModel := b.cfg.HelperModel
		if fastModel == "" {
			fastModel = model
		}
		var sb strings.Builder
		if mode != "profile" {
			fmt.Fprintf(&sb, "model = %q\n", model)
			fmt.Fprintf(&sb, "model_provider = %q\n", providerID)
			fmt.Fprintf(&sb, "model_context_window = %d\n", prof.ContextWindow)
			fmt.Fprintf(&sb, "model_auto_compact_token_limit = %d\n", prof.AutoCompactLimit)
			fmt.Fprintf(&sb, "tool_output_token_limit = %d\n", prof.ToolOutputLimit)
			if prof.ReasoningEffort != "" {
				fmt.Fprintf(&sb, "model_reasoning_effort = %q\n", prof.ReasoningEffort)
			}
			if prof.ReasoningSummary != "" {
				fmt.Fprintf(&sb, "model_reasoning_summary = %q\n", prof.ReasoningSummary)
			}
			if approvalPolicy != "" {
				fmt.Fprintf(&sb, "approval_policy = %q\n", approvalPolicy)
			}
			if sandboxMode != "" {
				fmt.Fprintf(&sb, "sandbox_mode = %q\n", sandboxMode)
			}
		}
		fmt.Fprintf(&sb, "\n[model_providers.%s]\n", providerID)
		fmt.Fprintf(&sb, "base_url = %q\n", baseOrigin+openAIPath)
		if envKey != "" {
			fmt.Fprintf(&sb, "env_key = %q\n", envKey)
		}
		fmt.Fprintf(&sb, "name = %q\n", providerName)
		fmt.Fprintf(&sb, "wire_api = %q\n", wireAPI)
		if mode != "profile" {
			for _, proj := range strings.Split(trustedProjects, ",") {
				p := strings.TrimSpace(proj)
				if p != "" {
					fmt.Fprintf(&sb, "\n[projects.%q]\ntrust_level = \"trusted\"\n", p)
				}
			}
			fmt.Fprintf(&sb, "\n[sandbox_workspace_write]\nnetwork_access = %v\n", netAccess)
		}
		if includeMCP {
			fmt.Fprintf(&sb, "\n[mcp_servers.tiiny-bridge]\nurl = %q\n", baseOrigin+"/mcp")
		}
		fmt.Fprintf(&sb, "\n# Temporary local profiles (codex --profile tiiny / codex --profile tiiny-fast):\n# Optional shell aliases: alias codex-local='codex --profile tiiny'  alias codex-cloud='codex'\n[profiles.tiiny]\nmodel = %q\nmodel_provider = %q\n\n[profiles.tiiny-fast]\nmodel = %q\nmodel_provider = %q\n",
			model, providerID, fastModel, providerID)
		cfgText = sb.String()
	case "claude":
		filename = "tiiny.json"
		keyRef := "${TIINY_BRIDGE_TOKEN}"
		if envKey != "" {
			keyRef = fmt.Sprintf("${%s}", envKey)
		}
		haikuModel := b.cfg.HelperModel
		if haikuModel == "" {
			haikuModel = model
		}
		settingsObj := map[string]any{
			"_comment": "Unsupported by Anthropic: Mode A fully-local Claude Code profile. Launch with: claude --settings ~/.claude/tiiny.json",
			"env": map[string]any{
				"ANTHROPIC_BASE_URL":                       baseOrigin + "/anthropic",
				"ANTHROPIC_AUTH_TOKEN":                     keyRef,
				"ANTHROPIC_MODEL":                          model,
				"ANTHROPIC_DEFAULT_OPUS_MODEL":             model,
				"ANTHROPIC_DEFAULT_SONNET_MODEL":           model,
				"ANTHROPIC_DEFAULT_HAIKU_MODEL":            haikuModel,
				"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            fmt.Sprintf("%d", prof.MaxOutputTokens),
				"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS":   "1",
				"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
				"DISABLE_PROMPT_CACHING":                   "1",
				"CLAUDE_CODE_DISABLE_THINKING":             "1",
				"CLAUDE_CODE_ATTRIBUTION_HEADER":           "0",
			},
		}
		bObj, _ := json.MarshalIndent(settingsObj, "", "  ")
		cfgText = string(bObj) + "\n"
	case "opencode":
		filename = "opencode.json"
		apiKeyVal := "tiiny"
		if envKey != "" {
			apiKeyVal = "{env:" + envKey + "}"
		}
		bObj, _ := json.MarshalIndent(map[string]any{
			"$schema": "https://opencode.ai/config.json",
			"provider": map[string]any{
				providerID: map[string]any{
					"npm":     "@ai-sdk/openai-compatible",
					"name":    providerName,
					"options": map[string]any{"baseURL": baseOrigin + openAIPath, "apiKey": apiKeyVal},
					"models": map[string]any{
						model: map[string]any{
							"name":  model,
							"limit": map[string]any{"context": prof.ContextWindow, "output": prof.MaxOutputTokens},
						},
					},
				},
			},
			"model": providerID + "/" + model,
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "mcp":
		filename = "mcp_config.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"mcpServers": map[string]any{
				"tiiny-bridge": map[string]any{"serverUrl": baseOrigin + "/mcp"},
			},
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "tiiny-desktop":
		filename = "tiiny-desktop-remote.sh"
		remoteHost := strings.Split(host, ":")[0]
		cfgText = fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
# Run on your remote PC (over WireGuard / Tailscale) so the official Tiiny Desktop app
# discovers and connects to your remote Tiiny through %s.
BIN="$(command -v tiiny-bridge || true)"
if [ -z "$BIN" ]; then
  echo "tiiny-bridge not found in PATH for $(uname -s)/$(uname -m)" >&2
  exit 1
fi
# Grant low-port bind capability once instead of running as root:
#   sudo setcap cap_net_bind_service=+ep "$BIN"
exec "$BIN" --tiinyos-compat --device-ip %s --listen 127.0.0.1:11435 \
  --tiinyos-http-addr 127.0.0.1:80 --tiinyos-upgrade-addr 127.0.0.1:5555 --tiinyos-discovery-addr 127.0.0.1:39218
`, baseOrigin, remoteHost)
	case "home-assistant":
		filename = "home-assistant-openai.yaml"
		cfgText = fmt.Sprintf(`# Home Assistant Extended OpenAI Conversation / Ollama config
base_url: %s/v1
api_key: tiiny
model: %s
`, baseOrigin, model)
	case "aider":
		filename = ".aider.conf.yml"
		weak := b.cfg.HelperModel
		if weak == "" {
			weak = model
		}
		cfgText = fmt.Sprintf("# Aider config (use --weak-model for local commits/summaries)\nopenai-api-base: %s/v1\nopenai-api-key: ${TIINY_BRIDGE_TOKEN}\nmodel: openai/%s\nweak-model: openai/%s\n", baseOrigin, model, weak)
	case "cline", "roo":
		filename = client + "-tiiny.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"apiProvider":       "openai",
			"openAiBaseUrl":     baseOrigin + "/v1",
			"openAiModelId":     model,
			"openAiApiKey":      "${TIINY_BRIDGE_TOKEN}",
			"planActSeparate":   true,
			"recommended_split": "Plan on cloud, Act on local Tiiny",
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "continue":
		filename = "continue-tiiny.json"
		fim := b.cfg.HelperModel
		if fim == "" {
			fim = model
		}
		bObj, _ := json.MarshalIndent(map[string]any{
			"models": []map[string]any{
				{"title": "Tiiny Local Chat", "provider": "openai", "apiBase": baseOrigin + "/v1", "model": model, "apiKey": "${TIINY_BRIDGE_TOKEN}", "roles": []string{"chat", "edit", "apply"}},
			},
			"tabAutocompleteModel": map[string]any{
				"title": "Tiiny Local FIM", "provider": "openai", "apiBase": baseOrigin + "/v1", "model": fim, "apiKey": "${TIINY_BRIDGE_TOKEN}",
			},
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "zed":
		filename = "zed-settings.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"language_models": map[string]any{
				"openai": map[string]any{"api_url": baseOrigin + "/v1", "available_models": []map[string]any{{"name": model, "max_tokens": prof.ContextWindow}}},
				"ollama": map[string]any{"api_url": baseOrigin + "/ollama"},
			},
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "copilot":
		filename = "vscode-copilot-byok.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"github.copilot.chat.byok.ollamaEndpoint": baseOrigin + "/ollama",
			"model": model,
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "goose":
		filename = "goose-profiles.yaml"
		cfgText = fmt.Sprintf("# Equivalent environment: GOOSE_PROVIDER=openai GOOSE_MODEL=%s\ndefault:\n  provider: openai\n  processor: %s\n  openai_host: %s\n  openai_api_key: ${TIINY_BRIDGE_TOKEN}\n", model, model, baseOrigin+"/v1")
	case "gemini-cli":
		filename = client + "-mcp.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"_note": "Use MCP delegation (T-AG-4) with tiiny-bridge --mcp-stdio",
			"mcpServers": map[string]any{
				"tiiny-bridge": map[string]any{
					"command": "tiiny-bridge",
					"args":    []string{"--mcp-stdio", "--mcp-url", baseOrigin + "/mcp"},
				},
			},
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "cursor":
		filename = "cursor-mcp-and-openai.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"openai": map[string]any{
				"apiBase": baseOrigin + "/v1",
				"model":   model,
				"apiKey":  "${TIINY_BRIDGE_TOKEN}",
			},
			"mcpServers": map[string]any{
				"tiiny-bridge": map[string]any{
					"command": "tiiny-bridge",
					"args":    []string{"--mcp-stdio", "--mcp-url", baseOrigin + "/mcp"},
				},
			},
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	case "obsidian", "kali", "blackarch":
		filename = client + "-tiiny.json"
		bObj, _ := json.MarshalIndent(map[string]any{
			"provider": "openai",
			"apiBase":  baseOrigin + "/v1",
			"model":    model,
			"apiKey":   "CHANGE_ME",
		}, "", "  ")
		cfgText = string(bObj) + "\n"
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported client (use codex|claude|opencode|aider|cline|roo|continue|zed|copilot|goose|gemini-cli|cursor|mcp|tiiny-desktop|home-assistant|obsidian|kali|blackarch)"})
		return
	}

	if q.Get("format") == "raw" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(cfgText))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"client":   client,
		"model":    model,
		"filename": filename,
		"base_url": baseOrigin,
		"profile":  prof,
		"config":   cfgText,
	})
}

func (b *Bridge) handleSingleModelLookup(w http.ResponseWriter, r *http.Request) {
	modelID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/v1/models/"))
	if modelID == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "Model not specified", "type": "invalid_request_error", "code": "model_not_found"}})
		return
	}
	base := b.activeDeviceURL()
	if base == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "No Tiiny device configured", "type": "server_error", "code": "no_device"}})
		return
	}
	code, raw, err := b.callDevice(r.Context(), base, http.MethodGet, "/api/v1/models", base.Host, nil)
	if err != nil || code >= 400 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "Failed to query Tiiny models", "type": "server_error", "code": "upstream_error"}})
		return
	}
	var parsed struct {
		Data []map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		for _, item := range parsed.Data {
			id, _ := item["fullname"].(string)
			if id == "" {
				id, _ = item["name"].(string)
			}
			if id == modelID {
				item["id"] = id
				item["object"] = "model"
				writeJSON(w, http.StatusOK, item)
				return
			}
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "Model not found: " + modelID, "type": "invalid_request_error", "code": "model_not_found"}})
}

func (b *Bridge) handleRouterTime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusOK, map[string]any{"unix": time.Now().Unix(), "utc": time.Now().UTC().Format(time.RFC3339)})
		return
	}
	var req struct {
		Unix int64 `json:"unix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Unix < 1700000000 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid unix timestamp"})
		return
	}
	synced := false
	if time.Now().Year() < 2025 {
		if err := exec.Command("date", "-s", fmt.Sprintf("@%d", req.Unix)).Run(); err == nil {
			synced = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "utc": time.Now().UTC().Format(time.RFC3339)})
}
