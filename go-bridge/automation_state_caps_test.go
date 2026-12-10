package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// lineSeparators is a run of raw U+2028 characters: 3 bytes each in a
// request body, 6 bytes each (" ") once encoding/json writes them back,
// so an entry that fits the API body cap does not fit it when saved.
func lineSeparators(n int) string {
	return strings.Repeat(" ", n)
}

func readStateFileBytes(t *testing.T, dir, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("state file %s: %v", name, err)
	}
	return raw
}

// A preset whose request body fits the 32 KiB cap but whose saved form does
// not is refused with 507 preset_storage_full; the store and presets.json are
// left as they were, so nothing is accepted that the loader would drop.
func TestPresetLargerThanItsSavedCapIsRefused(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	automationAdminCall(t, bridge, http.MethodPost, "/router/presets", `{"name":"small","system_prompt":"One line."}`)
	beforeStore := snapshotPresets()
	beforeFile := readStateFileBytes(t, dir, presetsStateFile)

	body := `{"name":"wide","system_prompt":"` + lineSeparators(10800) + `"}`
	if len(body) > maxPresetBytes {
		t.Fatalf("test body is %d bytes, must fit the %d-byte API cap", len(body), maxPresetBytes)
	}
	rec := authTestRequest(bridge, http.MethodPost, "/router/presets", body, automationTestToken, lanTestRemoteAddr)

	assertOpenAIErrorReply(t, rec, http.StatusInsufficientStorage, "preset_storage_full")
	if got := snapshotPresets(); !reflect.DeepEqual(got, beforeStore) {
		t.Fatalf("store changed after a refused preset: %d entries, want %d", len(got), len(beforeStore))
	}
	if got := readStateFileBytes(t, dir, presetsStateFile); !bytes.Equal(got, beforeFile) {
		t.Fatal("presets.json changed after a refused preset")
	}
}

// The same holds for a webhook whose saved form exceeds the 16 KiB entry cap:
// 507 webhook_storage_full, store and webhooks.json unchanged.
func TestWebhookLargerThanItsSavedCapIsRefused(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", `{"id":"wh_small","url":"https://hooks.example.invalid/small","events":["test.unfired"]}`)
	beforeStore := snapshotWebhooks()
	beforeFile := readStateFileBytes(t, dir, webhooksStateFile)

	body := `{"id":"wh_wide","url":"https://hooks.example.invalid/wide","events":["` + lineSeparators(5400) + `"]}`
	if len(body) > maxWebhookBytes {
		t.Fatalf("test body is %d bytes, must fit the %d-byte API cap", len(body), maxWebhookBytes)
	}
	rec := authTestRequest(bridge, http.MethodPost, "/router/webhooks", body, automationTestToken, lanTestRemoteAddr)

	assertOpenAIErrorReply(t, rec, http.StatusInsufficientStorage, "webhook_storage_full")
	if got := snapshotWebhooks(); !reflect.DeepEqual(got, beforeStore) {
		t.Fatalf("store changed after a refused webhook: %+v, want %+v", got, beforeStore)
	}
	if got := readStateFileBytes(t, dir, webhooksStateFile); !bytes.Equal(got, beforeFile) {
		t.Fatal("webhooks.json changed after a refused webhook")
	}
}
