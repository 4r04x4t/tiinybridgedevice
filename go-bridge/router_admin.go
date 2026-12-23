package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const maxTPLinkFirmwareBytes = 8126464 // 0x7C0000
const tpLinkBootloaderBytes = 131584   // 0x20200

type routerVPNRequest struct {
	Action       string `json:"action"`
	Address      string `json:"address"`
	ListenPort   *int   `json:"listen_port"`
	PeerName     string `json:"peer_name"`
	ClientPubKey string `json:"client_pubkey"`
	AllowedIP    string `json:"allowed_ip"`
	Endpoint     string `json:"endpoint"`
	// OmitQR leaves the QR code out of an add_peer reply, for callers (the
	// Telegram bot) that cannot show it and keep only the start of a reply.
	OmitQR bool `json:"omit_qr"`
}

// systemCommand and systemLookPath are the only way the router administration
// code starts or looks for host programs. They are variables so that the test
// binary can refuse and record every attempt (see testmain_test.go): a test
// must never run a real system command.
var (
	systemCommand  = exec.Command
	systemLookPath = exec.LookPath
)

// routerExec runs a system command and returns its combined output. It is a
// variable so a test can script the answers of uci, wifi, wg, mtd or an init
// script; by default it goes through systemCommand, so the guard above still
// sees every attempt.
var routerExec = func(name string, args ...string) ([]byte, error) {
	return runWithTimeout(systemCommand(name, args...), routerExecTimeout)
}

// routerExecTimeout bounds every program routerExec runs. The uci sequences
// hold routerUCIMu while they reload the network, the firewall or the Wi-Fi;
// a reload that hangs must not keep every later VPN and Wi-Fi request (and
// the Telegram handlers behind them) waiting on that mutex for ever.
var routerExecTimeout = 60 * time.Second

// runWithTimeout runs cmd and returns its combined output, like CombinedOutput,
// but kills it once timeout has passed. WaitDelay keeps Wait from waiting on
// a child the program started that still holds the output pipe open.
func runWithTimeout(cmd *exec.Cmd, timeout time.Duration) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		_ = cmd.Process.Kill()
	})
	err := cmd.Wait()
	timer.Stop()
	if err != nil && timedOut.Load() {
		return out.Bytes(), fmt.Errorf("stopped after %s: %w", timeout, errRouterExecTimeout)
	}
	return out.Bytes(), err
}

var errRouterExecTimeout = errors.New("the program did not finish in time")

// routerWifiInstalled reports whether this firmware build ships the Wi-Fi
// tools; a variable for the same reason as routerExec.
var routerWifiInstalled = func() bool {
	_, wifiErr := systemLookPath("wifi")
	_, uciErr := systemLookPath("uci")
	_, wpadErr := os.Stat("/etc/init.d/wpad")
	return wifiErr == nil && uciErr == nil && wpadErr == nil
}

// writeMethodNotAllowed answers 405 in the OpenAI error shape and names the
// methods the route accepts.
func writeMethodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
}

func runCmdTrimmed(name string, args ...string) string {
	out, err := routerExec(name, args...)
	if err != nil && len(out) == 0 {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func execCommandRestart() error {
	if localEnvPath != "" {
		return systemCommand("systemctl", "--user", "restart", "tiiny-bridge-local.service").Run()
	}
	return systemCommand("/etc/init.d/tiiny-bridge", "restart").Run()
}

func (b *Bridge) handleRouterInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET")
		return
	}
	releaseBytes, _ := os.ReadFile("/etc/openwrt_release")
	_, hasFirstboot := systemLookPath("firstboot")
	_, hasSysupgrade := systemLookPath("sysupgrade")
	_, hasMTD := systemLookPath("mtd")

	writeJSON(w, http.StatusOK, map[string]any{
		"uname":          sysInfoField(unameLine, "uname", "-a"),
		"uptime":         sysInfoField(uptimeLine, "uptime"),
		"memory":         sysInfoField(freeMegabytes, "free", "-m"),
		"storage":        sysInfoField(func() (string, error) { return diskUsage("/overlay", "/tmp") }, "df", "-h", "/overlay", "/tmp"),
		"usb0":           sysInfoField(func() (string, error) { return interfaceAddrs("usb0") }, "ip", "addr", "show", "usb0"),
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

// System files that hold persisted settings. They are variables so tests can
// point them at a temporary directory instead of the host's /etc.
var (
	initScriptPath = "/etc/init.d/tiiny-bridge"
	secretsEnvPath = "/etc/tiiny-bridge/secrets.env"
)

// settingsFileMu is held while a settings file is read, changed and written:
// two saves at once (WebUI and Telegram) would else undo each other's change.
// It is a leaf lock.
var settingsFileMu sync.Mutex

func persistSecretsEnvFile(updates map[string]string) error {
	if err := checkEnvValues(updates); err != nil {
		return err
	}
	if localEnvPath != "" {
		return rewriteLocalEnvFile(updates, nil)
	}
	return rewriteSecretsEnvFile(updates, nil)
}

// removeSecretsEnvKeys deletes keys from the secrets file and keeps the rest.
func removeSecretsEnvKeys(keys ...string) error {
	if localEnvPath != "" {
		return rewriteLocalEnvFile(nil, keys)
	}
	return rewriteSecretsEnvFile(nil, keys)
}

func rewriteSecretsEnvFile(updates map[string]string, remove []string) error {
	settingsFileMu.Lock()
	defer settingsFileMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(secretsEnvPath), 0700); err != nil {
		return err
	}
	raw, err := os.ReadFile(secretsEnvPath)
	if err != nil && !os.IsNotExist(err) {
		// Taken for an empty file, it would be replaced by the updates alone.
		return err
	}
	existing := map[string]string{}
	for _, ln := range strings.Split(string(raw), "\n") {
		if kv := strings.SplitN(strings.TrimSpace(ln), "=", 2); len(kv) == 2 && kv[0] != "" {
			existing[kv[0]] = kv[1]
		}
	}
	for k, v := range updates {
		existing[k] = quoteEnvValue(v)
	}
	for _, k := range remove {
		delete(existing, k)
	}
	lines := make([]string, 0, len(existing))
	for k, v := range existing {
		lines = append(lines, k+"="+v)
	}
	sort.Strings(lines)
	return replaceFileAtomic(secretsEnvPath, []byte(strings.Join(lines, "\n")+"\n"), 0600)
}

// persistInitEnvVars saves settings so they survive a restart: secrets go to
// the 0600 secrets file, everything else into the init script. It reports
// false with an error when a setting could not be stored, so callers never
// tell the user "saved" for a value that will be gone after the restart.
func persistInitEnvVars(updates map[string]string) (bool, error) {
	if err := checkEnvValues(updates); err != nil {
		return false, err
	}
	if localEnvPath != "" {
		if err := rewriteLocalEnvFile(updates, nil); err != nil {
			return false, err
		}
		return true, nil
	}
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
	}
	if len(initUpdates) == 0 {
		return len(secretUpdates) > 0, nil
	}
	missing, err := rewriteInitScript(initUpdates)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		return false, fmt.Errorf("init script does not forward %s; update %s", strings.Join(missing, ", "), initScriptPath)
	}
	return true, nil
}

// rewriteInitScript saves updates in the init script and returns the keys it
// could not store there.
func rewriteInitScript(updates map[string]string) ([]string, error) {
	settingsFileMu.Lock()
	defer settingsFileMu.Unlock()
	raw, err := os.ReadFile(initScriptPath)
	if err != nil {
		return nil, err
	}
	updated, missing := applyInitScriptUpdates(string(raw), updates)
	return missing, replaceFileAtomic(initScriptPath, []byte(updated), 0755)
}

// initScriptInsertMarker is the line before which new settings are added.
const initScriptInsertMarker = "SECRETS_FILE="

// applyInitScriptUpdates rewrites KEY="value" lines in the init script. A key
// without such a line is added before the secrets marker, provided the script
// forwards that variable to the service; keys the script never forwards are
// returned so the caller can report them, unless the value is the default.
func applyInitScriptUpdates(script string, updates map[string]string) (string, []string) {
	lines := strings.Split(script, "\n")
	pending := make(map[string]string, len(updates))
	for k, v := range updates {
		pending[k] = k + "=" + quoteEnvValue(v)
	}
	for i, line := range lines {
		key, _, found := strings.Cut(line, "=")
		if replacement, ok := pending[key]; found && ok {
			lines[i] = replacement
			delete(pending, key)
		}
	}
	var added, missing []string
	for key, definition := range pending {
		switch {
		case strings.Contains(script, "\"$"+key+"\""):
			added = append(added, definition)
		case !isUnsetDefault(key, updates[key]):
			missing = append(missing, key)
		}
	}
	sort.Strings(added)
	sort.Strings(missing)
	at := initScriptInsertIndex(lines)
	if len(added) > 0 && at < 0 {
		for _, definition := range added {
			key, _, _ := strings.Cut(definition, "=")
			missing = append(missing, key)
		}
		sort.Strings(missing)
		return strings.Join(lines, "\n"), missing
	}
	if len(added) > 0 {
		lines = append(lines[:at], append(added, lines[at:]...)...)
	}
	return strings.Join(lines, "\n"), missing
}

// isUnsetDefault reports whether value is what the service uses for key when
// the init script does not forward it, so a restart loses nothing. The WebUI
// sends the make-room choice with every save, and the init script of 0.3.0,
// which sysupgrade keeps, does not know it.
func isUnsetDefault(key, value string) bool {
	return key == "TIINY_HF_MAKE_ROOM" && value == hfMakeRoomOllama
}

func initScriptInsertIndex(lines []string) int {
	for i, line := range lines {
		if strings.HasPrefix(line, initScriptInsertMarker) || strings.HasPrefix(line, "start_service()") {
			return i
		}
	}
	return -1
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
		writeMethodNotAllowed(w, "GET, POST")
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
		writeMethodNotAllowed(w, "GET")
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
		writeMethodNotAllowed(w, "POST")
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
			"admin_users":      b.cfg.TGAdminUsers,
			"model":            b.cfg.TGModel,
			"mode":             b.cfg.TGMode,
			"secret_set":       b.cfg.TGWebhookSecret != "",
			"bridge_token_set": b.cfg.BridgeToken != "",
			"offline_mode":     b.cfg.OfflineMode,
		})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "GET, POST")
		return
	}
	// Pointers mark the fields where an empty value clears the setting; one
	// that was not sent stays as it is.
	var req struct {
		BotToken      string  `json:"bot_token"`
		AllowedUsers  *string `json:"allowed_users"`
		AdminUsers    *string `json:"admin_users"`
		Model         *string `json:"model"`
		Mode          string  `json:"mode"`
		WebhookSecret string  `json:"webhook_secret"`
		BridgeToken   string  `json:"bridge_token"`
		OfflineMode   *bool   `json:"offline_mode"`
		Restart       bool    `json:"restart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	updates := map[string]string{}
	allowedUsers := b.cfg.TGAllowedUsers
	if req.AllowedUsers != nil {
		allowedUsers, updates["TELEGRAM_ALLOWED_USERS"] = *req.AllowedUsers, *req.AllowedUsers
	}
	if req.Model != nil {
		updates["TELEGRAM_MODEL"] = *req.Model
	}
	var adminsNotAllowed []string
	if req.AdminUsers != nil {
		admins, err := normalizeTelegramUserList(*req.AdminUsers)
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_admin_users", err.Error())
			return
		}
		updates["TELEGRAM_ADMIN_USERS"] = admins
		adminsNotAllowed = telegramUsersMissingFrom(admins, allowedUsers)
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
			_ = execCommandRestart()
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"persisted":    persisted,
		"persist_note": note,
		// Admins that are not on the allow-list cannot use the bot at all.
		"admin_users_not_allowed": adminsNotAllowed,
		"restarting":              persisted && req.Restart,
	})
}

// routerUCIMu serializes every uci change made of several commands: staging,
// commit or revert, and the reload. The uci staging area is shared by the
// whole router, so without it one request's "uci revert" wipes, and its
// "uci commit" commits, another request's half-staged changes.
var routerUCIMu sync.Mutex

func runUCISteps(steps ...[]string) error {
	routerUCIMu.Lock()
	defer routerUCIMu.Unlock()
	for _, args := range steps {
		if len(args) == 0 {
			continue
		}
		if out, err := routerExec(args[0], args[1:]...); err != nil {
			_, _ = routerExec("uci", "revert", "wireless")
			return fmt.Errorf("%s failed: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// wifiOffConfirmation must be sent to turn the radio off: on a router whose
// only uplink for the caller is Wi-Fi, that request cuts the caller off.
const wifiOffConfirmation = "WIFI_OFF"

type routerWifiRequest struct {
	Enabled *bool  `json:"enabled"`
	Confirm string `json:"confirm"`
}

var routerWifiSteps = map[bool][][]string{
	true: {
		{"uci", "set", "wireless.radio0.disabled=0"},
		{"uci", "commit", "wireless"},
		{"/etc/init.d/wpad", "enable"},
		{"/etc/init.d/wpad", "start"},
		{"wifi", "reload"},
	},
	false: {
		{"uci", "set", "wireless.radio0.disabled=1"},
		{"uci", "commit", "wireless"},
		{"wifi", "down"},
		{"/etc/init.d/wpad", "stop"},
		{"/etc/init.d/wpad", "disable"},
	},
}

// decodeRouterWifiRequest accepts only an explicit choice. An empty body
// used to decode to enabled=false and switched the radio off.
func decodeRouterWifiRequest(w http.ResponseWriter, r *http.Request) (routerWifiRequest, bool) {
	var req routerWifiRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON body")
		return req, false
	}
	if req.Enabled == nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "wifi_enabled_required", `"enabled" must be given explicitly as true or false`)
		return req, false
	}
	if !*req.Enabled && req.Confirm != wifiOffConfirmation {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "wifi_off_unconfirmed", `turning router Wi-Fi off requires "confirm": "`+wifiOffConfirmation+`"`)
		return req, false
	}
	return req, true
}

func writeRouterWifiState(w http.ResponseWriter, installed bool) {
	disabled := runCmdTrimmed("uci", "-q", "get", "wireless.radio0.disabled")
	writeJSON(w, http.StatusOK, map[string]any{
		"wifi_installed": installed,
		"enabled":        installed && disabled != "1",
		"radio0_state":   disabled,
	})
}

func (b *Bridge) handleRouterWifi(w http.ResponseWriter, r *http.Request) {
	installed := routerWifiInstalled()
	if r.Method == http.MethodGet {
		writeRouterWifiState(w, installed)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	req, ok := decodeRouterWifiRequest(w, r)
	if !ok {
		return
	}
	if !installed {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "wifi_not_installed",
			"Router Wi-Fi packages are not installed in this firmware build (rebuild with KEEP_WIFI=1).")
		return
	}
	if err := runUCISteps(routerWifiSteps[*req.Enabled]...); err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wifi_uci_failed", err.Error())
		return
	}
	writeRouterWifiState(w, true)
}

// Replaceable in tests, like routerExec.
var (
	wireGuardDir     = "/etc/wireguard"
	wgKeyPair        = genWGKeyPair
	routerHasCommand = func(name string) bool {
		_, err := systemLookPath(name)
		return err == nil
	}
)

func genWGKeyPair() (priv, pub string, err error) {
	pOut, err := systemCommand("wg", "genkey").Output()
	if err != nil {
		return "", "", err
	}
	priv = strings.TrimSpace(string(pOut))
	cmd := systemCommand("wg", "pubkey")
	cmd.Stdin = strings.NewReader(priv + "\n")
	pubOut, err := cmd.Output()
	if err != nil {
		return "", "", err
	}
	return priv, strings.TrimSpace(string(pubOut)), nil
}

// routerStep is one command of a configuration change.
type routerStep struct {
	args     []string
	optional bool // may fail in normal operation, e.g. deleting an option that is not set yet
	secret   bool // values must not show up in error messages
}

func (step routerStep) describe() string {
	if !step.secret {
		return strings.Join(step.args, " ")
	}
	shown := make([]string, len(step.args))
	for i, arg := range step.args {
		name, _, hasValue := strings.Cut(arg, "=")
		shown[i] = name
		if hasValue {
			shown[i] = name + "=<hidden>"
		}
	}
	return strings.Join(shown, " ")
}

// runRouterSteps stops at the first command that fails, so a half-applied
// change is never committed or reported as done.
func runRouterSteps(steps []routerStep) error {
	for _, step := range steps {
		out, err := routerExec(step.args[0], step.args[1:]...)
		if err == nil || step.optional {
			continue
		}
		if step.secret {
			return fmt.Errorf("%s failed: %w", step.describe(), err)
		}
		return fmt.Errorf("%s failed: %w (%s)", step.describe(), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func revertUCIPackages(packages ...string) {
	for _, pkg := range packages {
		_, _ = routerExec("uci", "revert", pkg)
	}
}

// runRouterStepsLocked runs the steps under routerUCIMu and, when one fails,
// reverts the staged changes of the given packages before it lets go.
func runRouterStepsLocked(steps []routerStep, packages ...string) error {
	routerUCIMu.Lock()
	defer routerUCIMu.Unlock()
	if err := runRouterSteps(steps); err != nil {
		revertUCIPackages(packages...)
		return err
	}
	return nil
}

func hasControlChars(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func (b *Bridge) writeRouterVPNStatus(w http.ResponseWriter, hasWG bool) {
	wgShow := ""
	if hasWG {
		wgShow = runCmdTrimmed("wg", "show")
	}
	pubBytes, _ := os.ReadFile(filepath.Join(wireGuardDir, "router.pub"))
	writeJSON(w, http.StatusOK, map[string]any{
		"wireguard_installed": hasWG,
		"router_pubkey":       strings.TrimSpace(string(pubBytes)),
		"wg0_addr":            runCmdTrimmed("ip", "-4", "addr", "show", "wg0"),
		"wg_show":             wgShow,
		"tailscale_ip":        detectTailscaleIP(),
		"listen_addr":         b.cfg.ListenAddr,
	})
}

func (b *Bridge) handleRouterVPN(w http.ResponseWriter, r *http.Request) {
	hasWG := routerHasCommand("wg")
	if r.Method == http.MethodGet {
		b.writeRouterVPNStatus(w, hasWG)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	if !hasWG {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "wireguard_unavailable", "wireguard-tools (wg) not installed")
		return
	}
	var req routerVPNRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid request body")
		return
	}
	switch req.Action {
	case "setup_server":
		b.vpnSetupServer(w, req)
	case "add_peer":
		b.vpnAddPeer(w, req)
	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_vpn_action", "unsupported VPN action")
	}
}

// wireGuardServerParams validates the setup_server input. The values end up
// in uci and in the firewall, so nothing unparsed may pass.
func wireGuardServerParams(req routerVPNRequest) (addr string, port int, code, message string) {
	addr = strings.TrimSpace(req.Address)
	if addr == "" {
		addr = wireGuardDefaultServerAddr
	}
	prefix, err := netip.ParsePrefix(addr)
	if err != nil {
		return "", 0, "invalid_address", "address must be a valid IP prefix such as 10.66.66.1/24"
	}
	port = 51820
	if req.ListenPort != nil {
		port = *req.ListenPort
	}
	if port < 1 || port > 65535 {
		return "", 0, "invalid_listen_port", "listen_port must be between 1 and 65535"
	}
	return prefix.String(), port, "", ""
}

func loadOrCreateWireGuardKeys() (priv, pub string, err error) {
	keyPath, pubPath := filepath.Join(wireGuardDir, "router.key"), filepath.Join(wireGuardDir, "router.pub")
	privBytes, privErr := os.ReadFile(keyPath)
	pubBytes, pubErr := os.ReadFile(pubPath)
	priv, pub = strings.TrimSpace(string(privBytes)), strings.TrimSpace(string(pubBytes))
	if privErr == nil && pubErr == nil && priv != "" {
		return priv, pub, nil
	}
	if err := os.MkdirAll(wireGuardDir, 0700); err != nil {
		return "", "", err
	}
	if priv, pub, err = wgKeyPair(); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(keyPath, []byte(priv+"\n"), 0600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(pubPath, []byte(pub+"\n"), 0644); err != nil {
		return "", "", err
	}
	return priv, pub, nil
}

func wireGuardServerSteps(priv, addr string, port int) []routerStep {
	uci := func(args ...string) routerStep { return routerStep{args: append([]string{"uci"}, args...)} }
	return []routerStep{
		uci("set", "network.wg0=interface"),
		uci("set", "network.wg0.proto=wireguard"),
		{args: []string{"uci", "set", "network.wg0.private_key=" + priv}, secret: true},
		uci("set", fmt.Sprintf("network.wg0.listen_port=%d", port)),
		{args: []string{"uci", "delete", "network.wg0.addresses"}, optional: true},
		uci("add_list", "network.wg0.addresses="+addr),
		uci("commit", "network"),
		// Dropped first so that running the setup again does not list wg0 twice.
		{args: []string{"uci", "del_list", "firewall.@zone[0].network=wg0"}, optional: true},
		uci("add_list", "firewall.@zone[0].network=wg0"),
		uci("set", "firewall.allow_wg=rule"),
		uci("set", "firewall.allow_wg.name=Allow-WireGuard"),
		uci("set", "firewall.allow_wg.src=wan"),
		uci("set", fmt.Sprintf("firewall.allow_wg.dest_port=%d", port)),
		uci("set", "firewall.allow_wg.proto=udp"),
		uci("set", "firewall.allow_wg.target=ACCEPT"),
		uci("commit", "firewall"),
		{args: []string{"/etc/init.d/network", "reload"}},
		{args: []string{"/etc/init.d/firewall", "reload"}},
	}
}

func (b *Bridge) vpnSetupServer(w http.ResponseWriter, req routerVPNRequest) {
	addr, port, code, message := wireGuardServerParams(req)
	if code != "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", code, message)
		return
	}
	priv, pub, err := loadOrCreateWireGuardKeys()
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_keygen_failed", err.Error())
		return
	}
	if err := runRouterStepsLocked(wireGuardServerSteps(priv, addr, port), "network", "firewall"); err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_setup_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr, "listen_port": port, "router_pubkey": pub})
}

func isUCISectionName(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0
}

// registerWireGuardPeer adds the peer to the router. It reports false without
// an error only when this host has no uci at all (not an OpenWrt router).
// The caller holds routerUCIMu.
func registerWireGuardPeer(desc, clientPub, allowedIP string) (bool, error) {
	if !routerHasCommand("uci") {
		return false, nil
	}
	out, err := routerExec("uci", "add", "network", "wireguard_wg0")
	sec := strings.TrimSpace(string(out))
	if err != nil || !isUCISectionName(sec) {
		revertUCIPackages("network")
		return false, fmt.Errorf("uci add network wireguard_wg0 failed: %v", err)
	}
	steps := []routerStep{
		{args: []string{"uci", "set", "network." + sec + ".description=" + desc}},
		{args: []string{"uci", "set", "network." + sec + ".public_key=" + clientPub}},
		{args: []string{"uci", "set", "network." + sec + ".route_allowed_ips=1"}},
		{args: []string{"uci", "add_list", "network." + sec + ".allowed_ips=" + allowedIP}},
		{args: []string{"uci", "commit", "network"}},
		{args: []string{"/etc/init.d/network", "reload"}},
	}
	if err := runRouterSteps(steps); err != nil {
		revertUCIPackages("network")
		return false, err
	}
	return true, nil
}

// wireGuardEndpoint picks the host clients connect to. The value is written
// into a config file and a QR code, so a control character (a line break
// above all) would let it add settings of its own.
func (b *Bridge) wireGuardEndpoint(req routerVPNRequest) (string, bool) {
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" {
		endpoint = b.dynDNSSettings().domain
	}
	if endpoint == "" {
		return "<YOUR_PUBLIC_IP_OR_DYNDNS>", true
	}
	return endpoint, !hasControlChars(endpoint) && !strings.ContainsAny(endpoint, "' ")
}

// wireGuardClientRoutes lists the networks the client reaches through the
// tunnel: the WireGuard subnet and the router's LAN.
func wireGuardClientRoutes(allowedIP string, hasUCI bool) string {
	routes := []string{}
	if hasUCI {
		if fields := strings.Fields(runCmdTrimmed("uci", "-q", "get", "network.wg0.addresses")); len(fields) > 0 {
			if _, ipNet, err := net.ParseCIDR(fields[0]); err == nil {
				routes = append(routes, ipNet.String())
			}
		}
	}
	if len(routes) == 0 {
		if ip, _, err := net.ParseCIDR(allowedIP); err == nil && ip.To4() != nil {
			v4 := ip.To4()
			routes = append(routes, fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2]))
		}
	}
	if hasUCI {
		if ip := net.ParseIP(runCmdTrimmed("uci", "-q", "get", "network.lan.ipaddr")).To4(); ip != nil {
			routes = append(routes, fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2]))
		}
	}
	if len(routes) == 0 {
		return "0.0.0.0/0"
	}
	return strings.Join(routes, ", ")
}

func wireGuardListenPort(hasUCI bool) string {
	if hasUCI {
		if port := runCmdTrimmed("uci", "-q", "get", "network.wg0.listen_port"); port != "" {
			return port
		}
	}
	return "51820"
}

func (b *Bridge) vpnAddPeer(w http.ResponseWriter, req routerVPNRequest) {
	if code, message := validateWireGuardPeerRequest(req); code != "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", code, message)
		return
	}
	endpoint, ok := b.wireGuardEndpoint(req)
	if !ok {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_endpoint", "endpoint (or the configured DynDNS domain) contains invalid characters")
		return
	}
	// Without uci the peer cannot be registered: no config for a peer the
	// router would not know.
	hasUCI := routerHasCommand("uci")
	if !hasUCI {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "wireguard_unavailable", "uci not found: WireGuard peers can only be added on an OpenWrt router")
		return
	}
	clientPriv, clientPub := "<YOUR_CLIENT_PRIVATE_KEY>", strings.TrimSpace(req.ClientPubKey)
	if clientPub == "" {
		var err error
		if clientPriv, clientPub, err = wgKeyPair(); err != nil {
			writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_keygen_failed", err.Error())
			return
		}
	}
	allowedIP, registered, ok := addWireGuardPeer(w, req, clientPub)
	if !ok {
		return
	}
	routerPub, _ := os.ReadFile(filepath.Join(wireGuardDir, "router.pub"))
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:%s\nAllowedIPs = %s\nPersistentKeepalive = 25\n",
		clientPriv, allowedIP, strings.TrimSpace(string(routerPub)), endpoint, wireGuardListenPort(hasUCI), wireGuardClientRoutes(allowedIP, hasUCI))
	respData := map[string]any{"ok": true, "peer_registered": registered, "client_pubkey": clientPub, "allowed_ip": allowedIP, "client_conf": conf}
	if !req.OmitQR {
		addWireGuardQR(respData, conf)
	}
	writeJSON(w, http.StatusOK, respData)
}

// addWireGuardPeer picks the peer's address and registers the peer as one
// step under routerUCIMu, so two requests can neither pick the same address
// nor mix their staged uci changes. It answers an error itself.
func addWireGuardPeer(w http.ResponseWriter, req routerVPNRequest, clientPub string) (string, bool, bool) {
	routerUCIMu.Lock()
	defer routerUCIMu.Unlock()
	allowedIP, ok := wireGuardPeerAddress(w, req.AllowedIP)
	if !ok {
		return "", false, false
	}
	desc := sanitizeShellValue(req.PeerName)
	if desc == "" {
		desc = "remote-client"
	}
	registered, err := registerWireGuardPeer(desc, clientPub, allowedIP)
	if err != nil {
		// No config and no QR code for a peer the router does not know.
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_peer_failed", "peer was not added: "+err.Error())
		return "", false, false
	}
	return allowedIP, registered, true
}

func validateWireGuardPeerRequest(req routerVPNRequest) (string, string) {
	if strings.ContainsAny(req.PeerName, "\n\r'") {
		return "invalid_peer_name", "peer_name contains invalid control characters"
	}
	if hasControlChars(req.Endpoint) || strings.ContainsAny(req.Endpoint, "'") {
		return "invalid_endpoint", "endpoint contains invalid control characters"
	}
	clientPubKey := strings.TrimSpace(req.ClientPubKey)
	if clientPubKey != "" {
		if !isWireGuardKey(clientPubKey) || strings.ContainsAny(req.ClientPubKey, "\n\r'") {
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

// wireGuardDefaultServerAddr is the wg0 address setup_server uses when none
// is given. Peers are numbered inside its subnet.
const wireGuardDefaultServerAddr = "10.66.66.1/24"

// wireGuardMaxPeerCandidates bounds the search for a free peer address in a
// large (IPv6) subnet.
const wireGuardMaxPeerCandidates = 4096

// wireGuardAddrs is the address plan of wg0: the router's own address and
// the allowed IPs of every peer already configured.
type wireGuardAddrs struct {
	server netip.Prefix
	used   []netip.Prefix
}

// readWireGuardAddrs reads the address plan from uci. Without it a new peer
// could take over the address, and so the tunnel, of an existing one.
func readWireGuardAddrs() (wireGuardAddrs, error) {
	out, err := routerExec("uci", "-q", "show", "network")
	if err != nil {
		return wireGuardAddrs{}, fmt.Errorf("uci show network failed: %w", err)
	}
	return parseWireGuardAddrs(string(out)), nil
}

// parseWireGuardAddrs reads `uci show network` output. Peers are the
// sections of type wireguard_wg0, named (network.peer1) or anonymous
// (network.@wireguard_wg0[0]).
func parseWireGuardAddrs(show string) wireGuardAddrs {
	addrs := wireGuardAddrs{server: netip.MustParsePrefix(wireGuardDefaultServerAddr)}
	peers := map[string]bool{}
	allowed := map[string][]netip.Prefix{}
	for _, line := range strings.Split(show, "\n") {
		key, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "network."), "=")
		if !ok {
			continue
		}
		section, option, hasOption := strings.Cut(key, ".")
		switch {
		case !hasOption && value == "wireguard_wg0":
			peers[section] = true
		case section == "wg0" && option == "addresses":
			if list := uciListPrefixes(value); len(list) > 0 {
				addrs.server = list[0]
			}
		case option == "allowed_ips":
			allowed[section] = append(allowed[section], uciListPrefixes(value)...)
		}
	}
	for section, list := range allowed {
		if peers[section] {
			addrs.used = append(addrs.used, list...)
		}
	}
	return addrs
}

// uciListPrefixes parses a uci value such as '10.66.66.2/32' 'fd00::2/128'.
func uciListPrefixes(value string) []netip.Prefix {
	var list []netip.Prefix
	for _, field := range strings.Fields(value) {
		if p, err := netip.ParsePrefix(strings.Trim(field, `'"`)); err == nil {
			list = append(list, p)
		}
	}
	return list
}

// conflict names what p overlaps: the router's own address or a peer's.
func (a wireGuardAddrs) conflict(p netip.Prefix) string {
	if p.Overlaps(netip.PrefixFrom(a.server.Addr(), a.server.Addr().BitLen())) {
		return "the router's own WireGuard address " + a.server.Addr().String()
	}
	for _, used := range a.used {
		if p.Overlaps(used) {
			return "the peer address " + used.String()
		}
	}
	return ""
}

// nextFree returns the first host address of the wg0 subnet that no one
// uses. The IPv4 broadcast address is never handed out.
func (a wireGuardAddrs) nextFree() (netip.Prefix, bool) {
	subnet := a.server.Masked()
	bits := subnet.Addr().BitLen()
	addr := subnet.Addr().Next()
	for i := 0; i < wireGuardMaxPeerCandidates && subnet.Contains(addr); i++ {
		next := addr.Next()
		broadcast := addr.Is4() && subnet.Bits() < 31 && !subnet.Contains(next)
		candidate := netip.PrefixFrom(addr, bits)
		if !broadcast && a.conflict(candidate) == "" {
			return candidate, true
		}
		addr = next
	}
	return netip.Prefix{}, false
}

// wireGuardPeerAddress picks the address of a new peer: the one asked for if
// nobody uses it, else the next free one. It answers the error itself.
func wireGuardPeerAddress(w http.ResponseWriter, requested string) (string, bool) {
	addrs, err := readWireGuardAddrs()
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "wireguard_peer_failed", "peer was not added: "+err.Error())
		return "", false
	}
	if requested = strings.TrimSpace(requested); requested == "" {
		p, ok := addrs.nextFree()
		if !ok {
			writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "wireguard_subnet_full", "no free address left in the WireGuard subnet "+addrs.server.Masked().String())
		}
		return p.String(), ok
	}
	p, _ := netip.ParsePrefix(requested) // validateWireGuardPeerRequest checked it
	if reason := addrs.conflict(p); reason != "" {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "wireguard_address_in_use", "allowed_ip "+requested+" overlaps "+reason+"; leave allowed_ip empty to get the next free address")
		return "", false
	}
	return requested, true
}

// routerSettingsRequest uses pointers so that a field the client did not
// send stays as it is, instead of being reset to its zero value and saved.
type routerSettingsRequest struct {
	IdleUnloadMinutes *int    `json:"idle_unload_minutes"`
	MaxOutputTokens   *int    `json:"max_output_tokens"`
	MaxContextChars   *int    `json:"max_context_chars"`
	DefaultModel      *string `json:"default_model"`
	HelperModel       *string `json:"helper_model"`
	ClientTokens      *string `json:"client_tokens"`
	ResponsesMode     *string `json:"responses_mode"`
	WebTools          *bool   `json:"web_tools"`
	TiinyOSCompat     *bool   `json:"tiinyos_compat"`
	LanPassthrough    *bool   `json:"lan_passthrough"`
	OfflineMode       *bool   `json:"offline_mode"`
	AgentScheduler    *bool   `json:"agent_scheduler"`
	HFMakeRoom        *string `json:"hf_make_room"`
	Restart           bool    `json:"restart"`
}

// applyRouterSettings copies the fields present in req into cfg and returns
// the environment variables to persist for them. The caller holds the state
// lock.
func applyRouterSettings(cfg *Config, req routerSettingsRequest) map[string]string {
	env := map[string]string{}
	for _, field := range []struct {
		value, target *int
		key           string
	}{
		{req.IdleUnloadMinutes, &cfg.IdleUnloadMinutes, "TIINY_IDLE_UNLOAD_MINUTES"},
		{req.MaxOutputTokens, &cfg.MaxOutputTokens, "TIINY_MAX_OUTPUT_TOKENS"},
		{req.MaxContextChars, &cfg.MaxContextChars, "TIINY_MAX_CONTEXT_CHARS"},
	} {
		if field.value != nil {
			*field.target = *field.value
			env[field.key] = fmt.Sprintf("%d", *field.value)
		}
	}
	for _, field := range []struct {
		value, target *string
		key           string
	}{
		{req.DefaultModel, &cfg.DefaultModel, "TIINY_DEFAULT_MODEL"},
		{req.HelperModel, &cfg.HelperModel, "TIINY_HELPER_MODEL"},
	} {
		if field.value != nil {
			*field.target = strings.TrimSpace(*field.value)
			env[field.key] = *field.target
		}
	}
	for _, field := range []struct {
		value, target *bool
		key           string
	}{
		{req.WebTools, &cfg.WebTools, "TIINY_WEB_TOOLS"},
		{req.TiinyOSCompat, &cfg.TiinyOSCompat, "TIINYOS_COMPAT"},
		{req.LanPassthrough, &cfg.LanPassthrough, "BRIDGE_LAN_PASSTHROUGH"},
		{req.OfflineMode, &cfg.OfflineMode, "BRIDGE_OFFLINE"},
		{req.AgentScheduler, &cfg.AgentScheduler, "TIINY_AGENT_SCHEDULER"},
	} {
		if field.value != nil {
			*field.target = *field.value
			env[field.key] = fmt.Sprintf("%t", *field.value)
		}
	}
	if req.ClientTokens != nil && strings.TrimSpace(*req.ClientTokens) != "" {
		cfg.ClientTokens = strings.TrimSpace(*req.ClientTokens)
		env["BRIDGE_CLIENT_TOKENS"] = cfg.ClientTokens
	}
	if req.HFMakeRoom != nil && validHFMakeRoom(*req.HFMakeRoom) && *req.HFMakeRoom != "" {
		cfg.HFMakeRoom = *req.HFMakeRoom
		env["TIINY_HF_MAKE_ROOM"] = cfg.HFMakeRoom
	}
	if req.ResponsesMode != nil && (*req.ResponsesMode == "translate" || *req.ResponsesMode == "passthrough") {
		cfg.ResponsesMode = *req.ResponsesMode
		env["TIINY_RESPONSES_MODE"] = cfg.ResponsesMode
	}
	return env
}

func (b *Bridge) writeRouterSettings(w http.ResponseWriter) {
	b.state.mu.RLock()
	cfg := b.cfg
	b.state.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"idle_unload_minutes": cfg.IdleUnloadMinutes,
		"max_output_tokens":   cfg.MaxOutputTokens,
		"max_context_chars":   cfg.MaxContextChars,
		"default_model":       cfg.DefaultModel,
		"helper_model":        cfg.HelperModel,
		"client_tokens_set":   cfg.ClientTokens != "",
		"kiosk_token_set":     cfg.KioskToken != "",
		"responses_mode":      cfg.ResponsesMode,
		"web_tools":           cfg.WebTools,
		"tiinyos_compat":      cfg.TiinyOSCompat,
		"lan_passthrough":     cfg.LanPassthrough,
		"offline_mode":        cfg.OfflineMode,
		"agent_scheduler":     cfg.AgentScheduler,
		"schedule_utc_offset": cfg.ScheduleUTCOffset,
		"hf_make_room":        hfMakeRoomOrDefault(cfg.HFMakeRoom),
	})
}

func (b *Bridge) handleRouterSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.writeRouterSettings(w)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	var req routerSettingsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON body")
		return
	}
	b.state.mu.Lock()
	envMap := applyRouterSettings(&b.cfg, req)
	b.state.mu.Unlock()

	persisted, pErr := persistInitEnvVars(envMap)
	note := ""
	if pErr != nil {
		note = pErr.Error()
	}
	if persisted && req.Restart {
		b.goSafe("router-settings-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = execCommandRestart()
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"persisted": persisted, "persist_note": note, "restarting": persisted && req.Restart})
}

// webAppPort returns the device port of a /webapp/<port>/... path, or 0 when
// there is none. The admin check and the proxy both read the port here, so
// they cannot disagree about it.
func webAppPort(p string) int {
	rest, ok := strings.CutPrefix(p, "/webapp/")
	if !ok {
		return 0
	}
	portStr, _, _ := strings.Cut(rest, "/")
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return 0
	}
	return port
}

func (b *Bridge) handleWebAppPortProxy(w http.ResponseWriter, r *http.Request) {
	_, subPath, hasSlash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/webapp/"), "/")
	port := webAppPort(r.URL.Path)
	if port == 0 {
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
	// The caller keeps its own request: the audit record names its path.
	upstream := r.WithContext(r.Context())
	target := *r.URL
	target.Path = "/" + subPath
	upstream.URL = &target
	b.proxyTransparent(w, upstream, fmt.Sprintf("%s:%d", active.Hostname(), port), "")
}

func (b *Bridge) handleRouterSelfTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET")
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
	_, hasWG := systemLookPath("wg")
	checks = append(checks, checkItem{Name: "wireguard_cli", OK: hasWG == nil, Detail: map[bool]string{true: "installed", false: "not installed"}[hasWG == nil]})
	checks = append(checks, checkItem{Name: "router_memory", OK: true, Detail: runCmdTrimmed("free", "-m")})

	writeJSON(w, http.StatusOK, map[string]any{"checks": checks, "components": b.componentHealthSnapshot()})
}

func (b *Bridge) handleRouterFactoryReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "POST")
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
	if _, err := systemLookPath("firstboot"); err != nil {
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
		_ = systemCommand("sh", "-c", "firstboot -y && reboot").Run()
	})
}

// Temporary files for uploaded firmware. On OpenWrt /tmp is RAM, so an image
// must exist there only once and only while it is being flashed.
var (
	sysupgradeUploadPath = "/tmp/sysupgrade.bin"
	tplinkUploadPath     = "/tmp/tplink-upload.bin"
	tplinkStrippedPath   = "/tmp/tplink-stripped.bin"
)

// flashInProgress is set from the moment a firmware upload is accepted until
// the flash command returns. A second upload would otherwise truncate the
// image while it is being written to flash.
var flashInProgress atomic.Bool

const firmwareFormSlackBytes = 1 << 20

// streamUploadedFile copies the "firmware" part of a multipart upload straight
// to destPath. Nothing is spooled to memory or to other temp files, the body
// is cut off shortly after maxBytes, and destPath is removed on any failure.
func streamUploadedFile(r *http.Request, destPath string, maxBytes int64) (string, int64, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxBytes+firmwareFormSlackBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		return "", 0, fmt.Errorf("invalid multipart upload: %w", err)
	}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return "", 0, fmt.Errorf("missing 'firmware' form field")
		}
		if err != nil {
			return "", 0, fmt.Errorf("invalid multipart upload: %w", err)
		}
		if part.FormName() != "firmware" {
			continue
		}
		n, err := copyFirmwarePart(part, destPath, maxBytes)
		if err != nil {
			_ = os.Remove(destPath)
			return "", 0, err
		}
		return part.FileName(), n, nil
	}
}

func copyFirmwarePart(part io.Reader, destPath string, maxBytes int64) (int64, error) {
	out, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(part, maxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n == 0 || n > maxBytes {
		return 0, fmt.Errorf("firmware size %d bytes is out of valid range (1..%d)", n, maxBytes)
	}
	return n, nil
}

// beginFirmwareUpload performs the checks shared by both flash routes and
// takes the flash lock. It reports whether the handler may continue.
func beginFirmwareUpload(w http.ResponseWriter, r *http.Request, tool string) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return false
	}
	if r.Header.Get("X-Confirm-Restore") != "yes" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "confirmation_required", "Set X-Confirm-Restore: yes header")
		return false
	}
	if _, err := systemLookPath(tool); err != nil {
		writeOpenAIError(w, http.StatusNotImplemented, "invalid_request_error", "unsupported", tool+" binary not found (not running on OpenWrt)")
		return false
	}
	if !flashInProgress.CompareAndSwap(false, true) {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "flash_in_progress", "a firmware flash is already in progress")
		return false
	}
	return true
}

// runFlashCommand runs the flash tool. A successful flash reboots the router,
// so if the command returns at all the image is removed and the lock released.
func (b *Bridge) runFlashCommand(name, imagePath string, command ...string) {
	b.goSafe(name, func() {
		defer flashInProgress.Store(false)
		defer os.Remove(imagePath)
		time.Sleep(500 * time.Millisecond)
		if err := systemCommand(command[0], command[1:]...).Run(); err != nil {
			logEvent("error", "firmware", name+" command failed; the image was removed", map[string]any{"err": err.Error()})
		}
	})
}

func (b *Bridge) handleRouterUploadSysupgrade(w http.ResponseWriter, r *http.Request) {
	if !beginFirmwareUpload(w, r, "sysupgrade") {
		return
	}
	name, n, err := streamUploadedFile(r, sysupgradeUploadPath, 16<<20)
	if err != nil {
		flashInProgress.Store(false)
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_firmware_upload", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": name,
		"bytes":    n,
		"message":  "Running sysupgrade -n " + sysupgradeUploadPath + ". Do not power off the router!",
	})
	b.runFlashCommand("sysupgrade", sysupgradeUploadPath, "sysupgrade", "-n", sysupgradeUploadPath)
}

func (b *Bridge) handleRouterUploadTPLink(w http.ResponseWriter, r *http.Request) {
	if !beginFirmwareUpload(w, r, "mtd") {
		return
	}
	image, err := prepareTPLinkImage(r)
	if err != nil {
		flashInProgress.Store(false)
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_firmware_upload", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   "accepted",
		"filename": image.name,
		"stripped": image.stripped,
		"bytes":    image.size,
		"message":  "Running mtd -r write firmware. Do not power off the router!",
	})
	b.runFlashCommand("tplink-flash", image.path, "mtd", "-r", "write", image.path, "firmware")
}

type tplinkImage struct {
	name     string
	path     string
	size     int64
	stripped bool
}

// prepareTPLinkImage stores the upload, strips the bootloader when needed and
// checks the final size. It leaves no file behind when it returns an error.
func prepareTPLinkImage(r *http.Request) (tplinkImage, error) {
	name, n, err := streamUploadedFile(r, tplinkUploadPath, 16<<20)
	if err != nil {
		return tplinkImage{}, err
	}
	image := tplinkImage{name: name, path: tplinkUploadPath, size: n}
	if strings.Contains(strings.ToLower(name), "boot") || n > maxTPLinkFirmwareBytes {
		stripErr := stripBootloaderHeader(tplinkUploadPath, tplinkStrippedPath, tpLinkBootloaderBytes)
		_ = os.Remove(tplinkUploadPath)
		if stripErr != nil {
			_ = os.Remove(tplinkStrippedPath)
			return tplinkImage{}, stripErr
		}
		image.path, image.size, image.stripped = tplinkStrippedPath, n-tpLinkBootloaderBytes, true
	}
	if image.size <= 0 || image.size > maxTPLinkFirmwareBytes {
		_ = os.Remove(image.path)
		return tplinkImage{}, fmt.Errorf("final firmware size %d exceeds 0x7C0000 (%d bytes)", image.size, maxTPLinkFirmwareBytes)
	}
	return image, nil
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
		writeMethodNotAllowed(w, "GET")
		return
	}
	if b.cfg.OfflineMode {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "Bridge is in --offline mode; disable offline mode in Settings to search HuggingFace.", "type": "invalid_request_error", "code": "offline_mode"}})
		return
	}
	q := hfSearchQuery(strings.TrimSpace(r.URL.Query().Get("q")))
	if q == "" {
		q = "tiiny"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	hfURL := hfBaseURL + "/api/models?search=" + url.QueryEscape(q) + "&limit=15&sort=downloads&direction=-1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_request_error"}})
		return
	}
	resp, err := hfHTTPClient(15*time.Second, req.URL.Hostname()).Do(req)
	if err != nil {
		writeHFFetchError(w, err, http.StatusBadGateway, "hf_unreachable")
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 400 {
		writeHFHTTPError(w, resp.StatusCode, raw)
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
		writeMethodNotAllowed(w, "GET")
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfBaseURL+"/api/models/"+escapedRepo, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "hf_request_error"}})
		return
	}
	resp, err := hfHTTPClient(15*time.Second, req.URL.Hostname()).Do(req)
	if err != nil {
		writeHFFetchError(w, err, http.StatusBadGateway, "hf_unreachable")
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 400 {
		writeHFHTTPError(w, resp.StatusCode, raw)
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
						if v := intFromAnyClamped(chosen[k]); v > 0 {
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
	prof.AutoCompactLimit = defaultAutoCompactLimit(prof.ContextWindow)
	return model, prof
}

// defaultAutoCompactLimit is 68% of the context window, computed in int64 so
// that a large window does not overflow the 32-bit int of the router build.
func defaultAutoCompactLimit(contextWindow int) int {
	return int(int64(contextWindow) * 68 / 100)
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

// handleRouterClientConfig serves ready-made client configuration snippets; parameter parsing,
// the per-client builders and response writing live in client_config.go.
func (b *Bridge) handleRouterClientConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "GET, POST")
		return
	}
	req := b.parseClientConfigRequest(r)
	build, ok := clientConfigBuilders[req.Client]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": unsupportedClientConfigMessage})
		return
	}
	filename, cfgText := build(req)
	writeClientConfigResponse(w, req, filename, cfgText)
}

func (b *Bridge) handleSingleModelLookup(w http.ResponseWriter, r *http.Request) {
	modelID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/v1/models/"))
	if strings.HasPrefix(modelID, "hf.co/") {
		b.writeHFModelLookup(w, r, modelID)
		return
	}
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
	if err == nil && code == http.StatusBadGateway && b.writeLockedDiskError(w) {
		return
	}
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
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_timestamp", "invalid unix timestamp")
		return
	}
	synced := false
	if time.Now().Year() < 2025 {
		if err := systemCommand("date", "-s", fmt.Sprintf("@%d", req.Unix)).Run(); err == nil {
			synced = true
			b.noteClockSynced(r.Context())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "utc": time.Now().UTC().Format(time.RFC3339)})
}

// addWireGuardQR adds the QR code of a client configuration to a reply, or
// says why there is none.
func addWireGuardQR(respData map[string]any, conf string) {
	qrSVG := encodeQRSvg(conf)
	respData["qr_svg"] = qrSVG
	if qrSVG == "" {
		respData["qr_error"] = "config too long for QR — download .conf"
	}
}

// isWireGuardKey reports whether s is a WireGuard key: standard base64 of
// exactly 32 bytes.
func isWireGuardKey(s string) bool {
	decoded, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(decoded) == 32
}
