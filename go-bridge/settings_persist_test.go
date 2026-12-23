package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// persistedInitKeys are the non-secret settings the WebUI, CLI and Telegram
// handlers save through persistInitEnvVars.
var persistedInitKeys = []string{
	"TIINY_PINNED_MODEL", "TIINY_IDLE_UNLOAD_MINUTES", "TIINY_MAX_OUTPUT_TOKENS", "TIINY_MAX_CONTEXT_CHARS",
	"TIINY_DEFAULT_MODEL", "TIINY_HELPER_MODEL", "TIINY_WEB_TOOLS", "TIINYOS_COMPAT",
	"BRIDGE_LAN_PASSTHROUGH", "BRIDGE_OFFLINE", "BRIDGE_TLS_AUTO",
	"TELEGRAM_ALLOWED_USERS", "TELEGRAM_ADMIN_USERS", "TELEGRAM_MODEL", "TELEGRAM_MODE", "DYNDNS_PROVIDER", "DYNDNS_DOMAIN",
	"TIINY_RESPONSES_MODE", "TIINY_AGENT_SCHEDULER", "TIINY_HF_MAKE_ROOM",
}

// forwardOnlyInitKeys are settings the binary reads from its environment that no
// handler saves. On the router they can only be set by editing the init
// script, so it has to define and forward them as well.
var forwardOnlyInitKeys = []string{
	"TIINY_INSECURE_NO_AUTH", "TIINY_LANG", "TIINY_MCP_ROOT", "TIINY_CLOUD_DAILY_TOKEN_BUDGET",
	"TIINY_CLOUD_PRICE_PER_M", "TIINY_FALLBACK_CHAIN", "TIINY_MODEL_MAP", "TIINY_VISION_MODEL", "BRIDGE_LOG_LEVEL",
	"TIINY_SCHEDULE_UTC_OFFSET", "TIINY_EXT_MCP", "TIINY_HF_TIMEOUT",
}

func TestShippedInitScriptDefinesAndForwardsEverySetting(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	// Passed as command-line flags rather than environment variables.
	viaFlag := map[string]string{"TIINY_MAX_OUTPUT_TOKENS": "--max-output-tokens", "TIINY_MAX_CONTEXT_CHARS": "--max-context-chars"}
	for _, key := range append(append([]string{}, persistedInitKeys...), forwardOnlyInitKeys...) {
		if !regexp.MustCompile(`(?m)^` + key + `=`).MatchString(script) {
			t.Errorf("init script has no %s= line, so the setting cannot be set there or is lost on restart", key)
		}
		if flag, ok := viaFlag[key]; ok {
			if !strings.Contains(script, flag) {
				t.Errorf("init script does not pass %s", flag)
			}
			continue
		}
		if !strings.Contains(script, `env "`+key+`=$`+key+`"`) {
			t.Errorf("init script does not forward %s to the service", key)
		}
	}
	for key := range secretEnvKeys {
		if !strings.Contains(script, `env "`+key+`=$`+key+`"`) {
			t.Errorf("init script does not forward the secret %s from secrets.env", key)
		}
	}
	if strings.Contains(script, `--responses-mode "translate"`) {
		t.Error("init script hard-codes --responses-mode, so a saved responses mode is lost on restart")
	}
	if strings.Contains(script, "serverless") {
		t.Error("init script names a \"serverless\" Telegram mode; the binary only knows polling and webhook")
	}
}

func TestPersistInitEnvVarsAddsMissingKeysAndReportsUnknownOnes(t *testing.T) {
	dir := t.TempDir()
	previousInit, previousSecrets := initScriptPath, secretsEnvPath
	initScriptPath, secretsEnvPath = filepath.Join(dir, "tiiny-bridge"), filepath.Join(dir, "etc", "secrets.env")
	t.Cleanup(func() { initScriptPath, secretsEnvPath = previousInit, previousSecrets })

	// An older init script: it forwards the Telegram users but never defined them.
	older := "#!/bin/sh\nBRIDGE_OFFLINE=\"false\"\nSECRETS_FILE=\"/etc/tiiny-bridge/secrets.env\"\nstart_service() {\n" +
		"    [ -n \"$BRIDGE_OFFLINE\" ] && procd_append_param env \"BRIDGE_OFFLINE=$BRIDGE_OFFLINE\"\n" +
		"    [ -n \"$TELEGRAM_ALLOWED_USERS\" ] && procd_append_param env \"TELEGRAM_ALLOWED_USERS=$TELEGRAM_ALLOWED_USERS\"\n}\n"
	if err := os.WriteFile(initScriptPath, []byte(older), 0755); err != nil {
		t.Fatal(err)
	}

	persisted, err := persistInitEnvVars(map[string]string{
		"BRIDGE_OFFLINE": "true", "TELEGRAM_ALLOWED_USERS": "7,8", "TELEGRAM_BOT_TOKEN": "test-bot-token",
	})
	if err != nil || !persisted {
		t.Fatalf("persist = %v, %v", persisted, err)
	}
	got, _ := os.ReadFile(initScriptPath)
	for _, want := range []string{"BRIDGE_OFFLINE=\"true\"\n", "TELEGRAM_ALLOWED_USERS=\"7,8\"\nSECRETS_FILE="} {
		if !strings.Contains(string(got), want) {
			t.Errorf("init script lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(string(got), "test-bot-token") {
		t.Errorf("a secret was written into the init script")
	}
	secrets, err := os.ReadFile(secretsEnvPath)
	if err != nil || !strings.Contains(string(secrets), `TELEGRAM_BOT_TOKEN="test-bot-token"`) {
		t.Fatalf("secrets file = %q, %v", secrets, err)
	}
	if info, _ := os.Stat(secretsEnvPath); info == nil || info.Mode().Perm() != 0600 {
		t.Fatalf("secrets file mode is not 0600")
	}

	persisted, err = persistInitEnvVars(map[string]string{"BRIDGE_OFFLINE": "false", "DYNDNS_DOMAIN": "home.example"})
	if err == nil || persisted || !strings.Contains(err.Error(), "DYNDNS_DOMAIN") {
		t.Fatalf("a setting the script never forwards was reported as saved: %v, %v", persisted, err)
	}
	got, _ = os.ReadFile(initScriptPath)
	if !strings.Contains(string(got), "BRIDGE_OFFLINE=\"false\"\n") {
		t.Errorf("the applicable setting was not saved alongside the unknown one")
	}
}

// The WebUI sends the make-room choice with every save, and sysupgrade keeps
// the init script of 0.3.0, which does not forward it. The untouched default
// comes back after a restart anyway, so it must not fail the whole save (and
// skip its restart). Any other choice is lost and has to be reported.
func TestRouterSettingsMakeRoomWithAnOlderInitScript(t *testing.T) {
	for _, tc := range []struct {
		choice, want string
	}{
		{"ollama", `"persisted":true`},
		{"off", "init script does not forward TIINY_HF_MAKE_ROOM"},
	} {
		bridge := newSettingsBridge(t)
		rec := serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings",
			`{"max_output_tokens":256,"hf_make_room":"`+tc.choice+`"}`)
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("saving with make-room %q = %s, want %s", tc.choice, rec.Body.String(), tc.want)
		}
		script, _ := os.ReadFile(initScriptPath)
		if !strings.Contains(string(script), "\nTIINY_MAX_OUTPUT_TOKENS=\"256\"\n") {
			t.Errorf("make-room %q: the other setting was not saved:\n%s", tc.choice, script)
		}
	}
}
