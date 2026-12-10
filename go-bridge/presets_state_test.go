package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const automationTestToken = "test-admin-token"

// useAutomationStateDir points the private state directory at a fresh temp
// dir and gives the preset and webhook stores a clean start (built-in presets,
// no webhooks); both are restored when the test ends.
func useAutomationStateDir(t *testing.T) string {
	t.Helper()
	previousDir := bridgePrivateStateDir
	bridgePrivateStateDir = filepath.Join(t.TempDir(), "state")
	presetsMu.Lock()
	previousPresets := presetStore
	presetStore = builtinPresets()
	presetsMu.Unlock()
	webhooksMu.Lock()
	previousWebhooks := webhookStore
	webhookStore = map[string]WebhookSub{}
	webhooksMu.Unlock()
	t.Cleanup(func() {
		bridgePrivateStateDir = previousDir
		presetsMu.Lock()
		presetStore = previousPresets
		presetsMu.Unlock()
		webhooksMu.Lock()
		webhookStore = previousWebhooks
		webhooksMu.Unlock()
	})
	return bridgePrivateStateDir
}

func automationAdminCall(t *testing.T, bridge *Bridge, method, path, body string) {
	t.Helper()
	rec := authTestRequest(bridge, method, path, body, automationTestToken, lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s, want 200", method, path, rec.Code, rec.Body.String())
	}
}

func snapshotPresets() map[string]PromptPreset {
	presetsMu.Lock()
	defer presetsMu.Unlock()
	out := make(map[string]PromptPreset, len(presetStore))
	for k, v := range presetStore {
		out[k] = v
	}
	return out
}

// writeStateFile writes a state file the way an admin might hand-edit it.
func writeStateFile(t *testing.T, dir, name string, version int, entries []any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version": version, "entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	writeRawStateFile(t, dir, name, raw)
}

func writeRawStateFile(t *testing.T, dir, name string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertPrivateFileMode(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("state file %s: %v", path, err)
	}
	if mode := info.Mode().Perm(); mode != 0600 {
		t.Fatalf("state file %s mode = %o, want 600", path, mode)
	}
}

// Presets created, changed and deleted through the API are on disk, and a
// restarted bridge (built-ins only in memory) loads exactly the same set.
func TestPresetsSurviveRestart(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})

	automationAdminCall(t, bridge, http.MethodPost, "/router/presets", `{"name":"alpha","system_prompt":"Answer in one line.","max_tokens":128}`)
	automationAdminCall(t, bridge, http.MethodPost, "/router/presets", `{"name":"concise","system_prompt":"Shorter still.","temperature":0.3}`)
	automationAdminCall(t, bridge, http.MethodDelete, "/router/presets?name=coder", "")
	want := snapshotPresets()
	assertPrivateFileMode(t, filepath.Join(dir, presetsStateFile))

	presetsMu.Lock()
	presetStore = builtinPresets()
	presetsMu.Unlock()
	restarted := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	restarted.loadAutomationState()

	if got := snapshotPresets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restart presets = %+v, want %+v", got, want)
	}
}

// A hand-edited file cannot hold more than the API allows: entries without a
// name, duplicates, entries larger than the API body cap and entries over the
// 32-preset cap are dropped, each kind with a log line.
func TestPresetStateDropsEntriesTheAPIRefuses(t *testing.T) {
	dir := useAutomationStateDir(t)
	logs := captureLog(t)
	entries := []any{
		map[string]any{"name": "   "},
		map[string]any{"name": "dup", "system_prompt": "first"},
		map[string]any{"name": "dup", "system_prompt": "second"},
		map[string]any{"name": "huge", "system_prompt": strings.Repeat("x", maxPresetBytes)},
		"not an object",
	}
	for i := 0; i < maxPresets+8; i++ {
		entries = append(entries, map[string]any{"name": fmt.Sprintf("p%02d", i)})
	}
	writeStateFile(t, dir, presetsStateFile, automationStateVersion, entries)

	newRouteTestBridge(t, Config{}).loadAutomationState()

	got := snapshotPresets()
	if len(got) != maxPresets {
		t.Fatalf("loaded %d presets, want the cap %d", len(got), maxPresets)
	}
	if got["dup"].SystemPrompt != "first" {
		t.Fatalf("duplicate name: kept %q, want the first entry", got["dup"].SystemPrompt)
	}
	for _, name := range []string{"", "huge", "p31", "concise"} {
		if _, ok := got[name]; ok {
			t.Errorf("preset %q was loaded, want it dropped (or replaced by the file)", name)
		}
	}
	if len(logs.lines("dropping saved entry")) == 0 {
		t.Fatal("no drop line logged")
	}
}

// A missing, corrupt, oversized or wrong-version file leaves the built-in
// presets in place and says so in one log line.
func TestPresetStateIgnoresBadFiles(t *testing.T) {
	cases := map[string][]byte{
		"missing":       nil,
		"corrupt":       []byte(`{"version":1,"entries":[{"name":`),
		"wrong version": []byte(`{"version":99,"entries":[{"name":"x"}]}`),
		"oversized":     bytes.Repeat([]byte(" "), maxPresetsFileBytes+1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			dir := useAutomationStateDir(t)
			logs := captureLog(t)
			if raw != nil {
				writeRawStateFile(t, dir, presetsStateFile, raw)
			}
			newRouteTestBridge(t, Config{}).loadAutomationState()
			if got := snapshotPresets(); !reflect.DeepEqual(got, builtinPresets()) {
				t.Fatalf("presets = %+v, want the built-ins", got)
			}
			if got := logs.lines("[presets]"); len(got) != 1 {
				t.Fatalf("[presets] log lines = %q, want exactly 1", got)
			}
		})
	}
}

// A file that deleted every preset loads as an empty store, not as the
// built-ins: the admin's deletions stick.
func TestPresetStateKeepsDeletedBuiltins(t *testing.T) {
	dir := useAutomationStateDir(t)
	writeStateFile(t, dir, presetsStateFile, automationStateVersion, []any{})
	newRouteTestBridge(t, Config{}).loadAutomationState()
	if got := snapshotPresets(); len(got) != 0 {
		t.Fatalf("presets = %+v, want none", got)
	}
}
