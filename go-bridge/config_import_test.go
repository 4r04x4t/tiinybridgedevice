package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// importReply is the JSON answer of POST /router/config/import.
type importReply struct {
	Imported    bool     `json:"imported"`
	Persisted   bool     `json:"persisted"`
	PersistNote string   `json:"persist_note"`
	Skipped     []string `json:"skipped"`
}

func postConfigImport(t *testing.T, bridge *Bridge, body string) (int, importReply, string) {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodPost, "/router/config/import", body, "admin-token", lanTestRemoteAddr)
	var reply importReply
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("import reply is not JSON: %v: %s", err, rec.Body.String())
		}
	}
	return rec.Code, reply, rec.Body.String()
}

func TestConfigImportPersistsThroughInitScript(t *testing.T) {
	useShippedInitScript(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	deviceBefore, listenBefore := bridge.cfg.DeviceIP, bridge.cfg.ListenAddr
	body := `{"default_model":" org/model-a ","helper_model":"org/helper","model_map":"x=org/model-a",
		"fallback_chain":"org/model-a>org/model-b","pinned_model":"org/pinned","max_output_tokens":2048,
		"web_tools":true,"device_ip":"10.9.9.9","listen":"0.0.0.0:1"}`
	code, reply, raw := postConfigImport(t, bridge, body)
	if code != http.StatusOK || !reply.Imported || !reply.Persisted {
		t.Fatalf("import = %d %s, want 200 imported and persisted", code, raw)
	}
	if !containsString(reply.Skipped, "device_ip") || !containsString(reply.Skipped, "listen") {
		t.Fatalf("skipped = %v, want device_ip and listen", reply.Skipped)
	}
	bridge.state.mu.RLock()
	cfg := bridge.cfg
	bridge.state.mu.RUnlock()
	if cfg.DefaultModel != "org/model-a" || cfg.HelperModel != "org/helper" || cfg.ModelMap != "x=org/model-a" ||
		cfg.FallbackChain != "org/model-a>org/model-b" || cfg.MaxOutputTokens != 2048 || !cfg.WebTools || cfg.PinnedModel != "org/pinned" {
		t.Fatalf("runtime config after import = %+v", cfg)
	}
	if cfg.DeviceIP != deviceBefore || cfg.ListenAddr != listenBefore {
		t.Fatalf("import moved deployment addresses: device_ip=%q listen=%q", cfg.DeviceIP, cfg.ListenAddr)
	}
	for key, want := range map[string]string{
		"TIINY_DEFAULT_MODEL":     `TIINY_DEFAULT_MODEL="org/model-a"`,
		"TIINY_HELPER_MODEL":      `TIINY_HELPER_MODEL="org/helper"`,
		"TIINY_MODEL_MAP":         `TIINY_MODEL_MAP="x=org/model-a"`,
		"TIINY_FALLBACK_CHAIN":    `TIINY_FALLBACK_CHAIN="org/model-a>org/model-b"`,
		"TIINY_PINNED_MODEL":      `TIINY_PINNED_MODEL="org/pinned"`,
		"TIINY_MAX_OUTPUT_TOKENS": `TIINY_MAX_OUTPUT_TOKENS="2048"`,
		"TIINY_WEB_TOOLS":         `TIINY_WEB_TOOLS="true"`,
	} {
		if got := savedInitLine(t, key); got != want {
			t.Errorf("init script line for %s = %q, want %q", key, got, want)
		}
	}
}

func TestConfigImportRoundTripsAnExport(t *testing.T) {
	useShippedInitScript(t)
	source := newRouteTestBridge(t, Config{BridgeToken: "admin-token", DefaultModel: "org/a", HelperModel: "org/h",
		ModelMap: "m=org/a", FallbackChain: "org/a>org/b", MaxOutputTokens: 1000, MaxContextChars: 9000,
		IdleUnloadMinutes: 7, WebTools: true})
	export := authTestRequest(source, http.MethodGet, "/router/config/export", "", "admin-token", lanTestRemoteAddr)
	if export.Code != http.StatusOK {
		t.Fatalf("export = %d %s", export.Code, export.Body.String())
	}
	target := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	code, reply, raw := postConfigImport(t, target, export.Body.String())
	if code != http.StatusOK || !reply.Persisted {
		t.Fatalf("import of an export = %d %s", code, raw)
	}
	got, want := target.cfg, source.cfg
	if got.DefaultModel != want.DefaultModel || got.HelperModel != want.HelperModel || got.ModelMap != want.ModelMap ||
		got.FallbackChain != want.FallbackChain || got.MaxOutputTokens != want.MaxOutputTokens ||
		got.MaxContextChars != want.MaxContextChars || got.IdleUnloadMinutes != want.IdleUnloadMinutes || got.WebTools != want.WebTools {
		t.Fatalf("round trip differs:\n got  %+v\n want %+v", got, want)
	}
}

func TestConfigImportRejectsBadInputBeforeChangingAnything(t *testing.T) {
	script := useShippedInitScript(t)
	before, _ := os.ReadFile(script)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", DefaultModel: "org/keep"})
	for name, body := range map[string]string{
		"bad json":       `{"default_model":`,
		"bad model id":   `{"default_model":"org/ok","pinned_model":"bad model;rm"}`,
		"bad helper id":  `{"helper_model":"$(x)"}`,
		"wrong own type": `{"max_output_tokens":"many"}`,
	} {
		rec := authTestRequest(bridge, http.MethodPost, "/router/config/import", body, "admin-token", lanTestRemoteAddr)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400: %s", name, rec.Code, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), "")
	}
	if bridge.cfg.DefaultModel != "org/keep" {
		t.Fatalf("a rejected import changed the default model to %q", bridge.cfg.DefaultModel)
	}
	if after, _ := os.ReadFile(script); string(after) != string(before) {
		t.Fatal("a rejected import rewrote the init script")
	}
}

func TestConfigImportReportsAMissingInitScript(t *testing.T) {
	useShippedInitScript(t)
	if err := os.Remove(initScriptPath); err != nil {
		t.Fatal(err)
	}
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	code, reply, raw := postConfigImport(t, bridge, `{"default_model":"org/model-a"}`)
	if code != http.StatusOK || reply.Persisted || reply.PersistNote == "" {
		t.Fatalf("import without an init script = %d %s, want persisted false with a note", code, raw)
	}
	if bridge.cfg.DefaultModel != "org/model-a" {
		t.Fatalf("runtime default model = %q", bridge.cfg.DefaultModel)
	}
}

func TestConfigImportEmptyPinClearsThePin(t *testing.T) {
	useShippedInitScript(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", PinnedModel: "org/pinned"})
	code, _, raw := postConfigImport(t, bridge, `{"pinned_model":""}`)
	if code != http.StatusOK || bridge.getPinnedModel() != "" {
		t.Fatalf("import with an empty pin = %d %s, pin %q", code, raw, bridge.getPinnedModel())
	}
	if got := savedInitLine(t, "TIINY_PINNED_MODEL"); got != `TIINY_PINNED_MODEL=""` {
		t.Fatalf("init script pin line = %q", got)
	}
}

func TestConfigImportWrongMethodIs405(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	rec := authTestRequest(bridge, http.MethodGet, "/router/config/import", "", "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
		t.Fatalf("GET import = %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "method_not_allowed")
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if strings.TrimSpace(s) == want {
			return true
		}
	}
	return false
}
