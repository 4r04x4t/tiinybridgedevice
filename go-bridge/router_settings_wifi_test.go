package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertOpenAIErrorReply(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var reply struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Error.Message == "" || reply.Error.Type == "" {
		t.Fatalf("reply is not in the OpenAI error shape: %q", rec.Body.String())
	}
	if code != "" && reply.Error.Code != code {
		t.Fatalf("error code = %q, want %q", reply.Error.Code, code)
	}
}

func serveHandler(handler http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

const settingsInitScript = `#!/bin/sh
TIINY_IDLE_UNLOAD_MINUTES="15"
TIINY_MAX_OUTPUT_TOKENS="512"
TIINY_MAX_CONTEXT_CHARS="9000"
TIINY_DEFAULT_MODEL="model-a"
TIINY_HELPER_MODEL="helper-a"
TIINY_WEB_TOOLS="true"
TIINYOS_COMPAT="true"
BRIDGE_LAN_PASSTHROUGH="true"
BRIDGE_OFFLINE="true"
SECRETS_FILE="/etc/tiiny-bridge/secrets.env"
`

func newSettingsBridge(t *testing.T) *Bridge {
	t.Helper()
	dir := t.TempDir()
	previousInit, previousSecrets := initScriptPath, secretsEnvPath
	initScriptPath, secretsEnvPath = filepath.Join(dir, "tiiny-bridge"), filepath.Join(dir, "etc", "secrets.env")
	t.Cleanup(func() { initScriptPath, secretsEnvPath = previousInit, previousSecrets })
	if err := os.WriteFile(initScriptPath, []byte(settingsInitScript), 0644); err != nil {
		t.Fatal(err)
	}
	return newRouteTestBridge(t, Config{
		IdleUnloadMinutes: 15, MaxOutputTokens: 512, MaxContextChars: 9000,
		DefaultModel: "model-a", HelperModel: "helper-a", ResponsesMode: "translate",
		WebTools: true, TiinyOSCompat: true, LanPassthrough: true, OfflineMode: true,
	})
}

func TestRouterSettingsPostChangesOnlyTheFieldsItNames(t *testing.T) {
	bridge := newSettingsBridge(t)
	rec := serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings", `{"max_output_tokens":256}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	want := Config{
		IdleUnloadMinutes: 15, MaxOutputTokens: 256, MaxContextChars: 9000,
		DefaultModel: "model-a", HelperModel: "helper-a",
		WebTools: true, TiinyOSCompat: true, LanPassthrough: true, OfflineMode: true,
	}
	got := bridge.cfg
	if got.IdleUnloadMinutes != want.IdleUnloadMinutes || got.MaxOutputTokens != want.MaxOutputTokens ||
		got.MaxContextChars != want.MaxContextChars || got.DefaultModel != want.DefaultModel ||
		got.HelperModel != want.HelperModel || got.WebTools != want.WebTools ||
		got.TiinyOSCompat != want.TiinyOSCompat || got.LanPassthrough != want.LanPassthrough ||
		got.OfflineMode != want.OfflineMode {
		t.Fatalf("a one-field request reset other live settings: %+v", map[string]any{
			"idle": got.IdleUnloadMinutes, "max_out": got.MaxOutputTokens, "max_ctx": got.MaxContextChars,
			"default": got.DefaultModel, "helper": got.HelperModel, "web": got.WebTools,
			"tiinyos": got.TiinyOSCompat, "lan": got.LanPassthrough, "offline": got.OfflineMode,
		})
	}
	wantScript := strings.Replace(settingsInitScript, `TIINY_MAX_OUTPUT_TOKENS="512"`, `TIINY_MAX_OUTPUT_TOKENS="256"`, 1)
	script, _ := os.ReadFile(initScriptPath)
	if string(script) != wantScript {
		t.Fatalf("a one-field request rewrote other persisted settings:\n%s", script)
	}
}

func TestRouterSettingsPostCanStillSetZeroAndFalse(t *testing.T) {
	bridge := newSettingsBridge(t)
	rec := serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings",
		`{"idle_unload_minutes":0,"web_tools":false,"default_model":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if bridge.cfg.IdleUnloadMinutes != 0 || bridge.cfg.WebTools || bridge.cfg.DefaultModel != "" {
		t.Fatal("explicit zero values were not applied")
	}
	if bridge.cfg.HelperModel != "helper-a" || !bridge.cfg.OfflineMode {
		t.Fatal("fields that were not sent changed")
	}
}

func TestRouterSettingsErrorsUseOpenAIShape(t *testing.T) {
	bridge := newSettingsBridge(t)
	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings", `{`), http.StatusBadRequest, "invalid_json")
	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterSettings, http.MethodDelete, "/router/settings", ``), http.StatusMethodNotAllowed, "method_not_allowed")
	if bridge.cfg.MaxOutputTokens != 512 {
		t.Fatal("a rejected request changed settings")
	}
}

func stubWifiInstalled(t *testing.T, installed bool) {
	t.Helper()
	previous := routerWifiInstalled
	routerWifiInstalled = func() bool { return installed }
	t.Cleanup(func() { routerWifiInstalled = previous })
}

func TestRouterWifiPostNeedsExplicitEnabledAndConfirmedOff(t *testing.T) {
	stubWifiInstalled(t, true)
	commands := stubRouterExec(t, nil)
	bridge := newRouteTestBridge(t, Config{})
	cases := []struct{ body, code string }{
		{`{}`, "wifi_enabled_required"},
		{`{"confirm":"WIFI_OFF"}`, "wifi_enabled_required"},
		{`{"enabled":null}`, "wifi_enabled_required"},
		{`{"enabled":false}`, "wifi_off_unconfirmed"},
		{`{"enabled":false,"confirm":"yes"}`, "wifi_off_unconfirmed"},
		{`{"enabled":`, "invalid_json"},
	}
	for _, tc := range cases {
		rec := serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi", tc.body)
		assertOpenAIErrorReply(t, rec, http.StatusBadRequest, tc.code)
	}
	if commands.ran("uci set") || commands.ran("wifi") {
		t.Fatalf("a rejected request changed the radio: %v", commands.lines())
	}
}

func TestRouterWifiPostRunsTheRequestedChange(t *testing.T) {
	stubWifiInstalled(t, true)
	bridge := newRouteTestBridge(t, Config{})

	commands := stubRouterExec(t, nil)
	rec := serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi", `{"enabled":false,"confirm":"WIFI_OFF"}`)
	if rec.Code != http.StatusOK || !commands.ran("uci set wireless.radio0.disabled=1") || !commands.ran("wifi down") {
		t.Fatalf("confirmed off: status = %d commands = %v", rec.Code, commands.lines())
	}

	commands = stubRouterExec(t, nil)
	rec = serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi", `{"enabled":true}`)
	if rec.Code != http.StatusOK || !commands.ran("uci set wireless.radio0.disabled=0") || !commands.ran("wifi reload") {
		t.Fatalf("on: status = %d commands = %v", rec.Code, commands.lines())
	}
}

func TestRouterWifiErrorsUseOpenAIShape(t *testing.T) {
	stubWifiInstalled(t, false)
	stubRouterExec(t, nil)
	bridge := newRouteTestBridge(t, Config{})
	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterWifi, http.MethodPut, "/router/wifi", ``), http.StatusMethodNotAllowed, "method_not_allowed")
	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi", `{"enabled":true}`), http.StatusBadRequest, "wifi_not_installed")
}
