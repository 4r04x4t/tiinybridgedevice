package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useShippedInitScript points the bridge at a copy of the shipped OpenWrt
// init script and returns the copy's path.
func useShippedInitScript(t *testing.T) string {
	t.Helper()
	shipped, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	previousInit, previousSecrets := initScriptPath, secretsEnvPath
	initScriptPath, secretsEnvPath = filepath.Join(dir, "tiiny-bridge"), filepath.Join(dir, "etc", "secrets.env")
	t.Cleanup(func() { initScriptPath, secretsEnvPath = previousInit, previousSecrets })
	if err := os.WriteFile(initScriptPath, shipped, 0755); err != nil {
		t.Fatal(err)
	}
	return initScriptPath
}

func TestRouterSettingsPersistTheResponsesMode(t *testing.T) {
	script := useShippedInitScript(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ResponsesMode: "translate"})

	rec := authTestRequest(bridge, http.MethodPost, "/router/settings", `{"responses_mode":"passthrough"}`, "admin-token", lanTestRemoteAddr)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("POST /router/settings = %d %s", rec.Code, rec.Body.String())
	}
	if bridge.cfg.ResponsesMode != "passthrough" {
		t.Fatalf("running responses mode = %q", bridge.cfg.ResponsesMode)
	}
	saved, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "\nTIINY_RESPONSES_MODE=\"passthrough\"\n") {
		t.Fatal("the init script does not carry the saved responses mode, so a restart goes back to translate")
	}
}

func TestRouterSettingsIgnoreAnUnknownResponsesMode(t *testing.T) {
	cfg := Config{ResponsesMode: "translate"}
	unknown := "sideways"

	env := applyRouterSettings(&cfg, routerSettingsRequest{ResponsesMode: &unknown})

	if _, saved := env["TIINY_RESPONSES_MODE"]; saved || cfg.ResponsesMode != "translate" {
		t.Fatalf("unknown mode was applied: cfg=%q env=%v", cfg.ResponsesMode, env)
	}
}
