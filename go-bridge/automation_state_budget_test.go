package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The router overlay has well under 1 MiB free, and an atomic write needs room
// for the old file and its replacement at once, so each state file has a
// small total flash budget besides the per-entry cap.
const (
	presetsFlashBudget  = 128 * 1024
	webhooksFlashBudget = 64 * 1024
)

func stateFileSize(t *testing.T, dir, name string) int {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("state file %s: %v", name, err)
	}
	return int(info.Size())
}

// fillUntilRefused posts bodies from next until one is refused and returns
// the index and body of that reply; every accepted change keeps the file in budget.
func fillUntilRefused(t *testing.T, bridge *Bridge, path, dir, file string, budget int, next func(int) string) (int, []byte) {
	t.Helper()
	for i := 0; i < 64; i++ {
		rec := authTestRequest(bridge, http.MethodPost, path, next(i), automationTestToken, lanTestRemoteAddr)
		if rec.Code == http.StatusOK {
			if size := stateFileSize(t, dir, file); size > budget {
				t.Fatalf("%s is %d bytes after an accepted change, budget %d", file, size, budget)
			}
			continue
		}
		assertOpenAIErrorReply(t, rec, http.StatusInsufficientStorage, "")
		return i, rec.Body.Bytes()
	}
	t.Fatalf("%s accepted 64 large entries; the file budget is not enforced", path)
	return 0, nil
}

// Large presets that each fit the 32 KiB entry cap fill presets.json up to its
// flash budget; the next one gets 507 preset_storage_full and changes neither
// the store nor the file, and a delete still shrinks the file.
func TestPresetFileStaysWithinItsFlashBudget(t *testing.T) {
	if maxPresetsFileBytes != presetsFlashBudget {
		t.Fatalf("maxPresetsFileBytes = %d, want the %d-byte flash budget", maxPresetsFileBytes, presetsFlashBudget)
	}
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	prompt := strings.Repeat("x", 30*1024)
	body := func(i int) string { return fmt.Sprintf(`{"name":"big%02d","system_prompt":"%s"}`, i, prompt) }

	automationAdminCall(t, bridge, http.MethodPost, "/router/presets", body(0))
	refusedAt, reply := fillUntilRefused(t, bridge, "/router/presets", dir, presetsStateFile, presetsFlashBudget, func(i int) string { return body(i + 1) })
	if !bytes.Contains(reply, []byte(`"preset_storage_full"`)) {
		t.Fatalf("refusal reply = %s, want code preset_storage_full", reply)
	}
	if refusedAt == 0 {
		t.Fatal("the second large preset was refused; the budget is smaller than intended")
	}

	full := snapshotPresets()
	fullFile := readStateFileBytes(t, dir, presetsStateFile)
	rec := authTestRequest(bridge, http.MethodPost, "/router/presets", body(refusedAt+1), automationTestToken, lanTestRemoteAddr)
	assertOpenAIErrorReply(t, rec, http.StatusInsufficientStorage, "preset_storage_full")
	if !reflect.DeepEqual(snapshotPresets(), full) || !bytes.Equal(readStateFileBytes(t, dir, presetsStateFile), fullFile) {
		t.Fatal("a refused preset changed the store or presets.json")
	}

	automationAdminCall(t, bridge, http.MethodDelete, "/router/presets?name=big00", "")
	if size := stateFileSize(t, dir, presetsStateFile); size >= len(fullFile) {
		t.Fatalf("presets.json is %d bytes after a delete, want less than %d", size, len(fullFile))
	}
}

// The same budget holds for webhooks.json: 507 webhook_storage_full once the
// file would pass it, with the store and file unchanged.
func TestWebhookFileStaysWithinItsFlashBudget(t *testing.T) {
	if maxWebhooksFileBytes != webhooksFlashBudget {
		t.Fatalf("maxWebhooksFileBytes = %d, want the %d-byte flash budget", maxWebhooksFileBytes, webhooksFlashBudget)
	}
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	long := strings.Repeat("e", 15*1024)
	body := func(i int) string {
		return fmt.Sprintf(`{"id":"wh_big%02d","url":"https://hooks.example.invalid/n","events":["test.unfired","%s"]}`, i, long)
	}

	automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", body(0))
	refusedAt, reply := fillUntilRefused(t, bridge, "/router/webhooks", dir, webhooksStateFile, webhooksFlashBudget, func(i int) string { return body(i + 1) })
	if !bytes.Contains(reply, []byte(`"webhook_storage_full"`)) {
		t.Fatalf("refusal reply = %s, want code webhook_storage_full", reply)
	}
	if refusedAt == 0 {
		t.Fatal("the second large webhook was refused; the budget is smaller than intended")
	}
	full := snapshotWebhooks()
	fullFile := readStateFileBytes(t, dir, webhooksStateFile)
	rec := authTestRequest(bridge, http.MethodPost, "/router/webhooks", body(refusedAt+1), automationTestToken, lanTestRemoteAddr)
	assertOpenAIErrorReply(t, rec, http.StatusInsufficientStorage, "webhook_storage_full")
	if !reflect.DeepEqual(snapshotWebhooks(), full) || !bytes.Equal(readStateFileBytes(t, dir, webhooksStateFile), fullFile) {
		t.Fatal("a refused webhook changed the store or webhooks.json")
	}
}

// A valid file larger than the flash budget (left by an older build or edited
// by hand) is ignored at start with one log line, like any oversized file.
func TestStateFilesOverTheFlashBudgetAreIgnored(t *testing.T) {
	cases := []struct {
		file, area string
		budget     int
		entry      string
	}{
		{presetsStateFile, "[presets]", presetsFlashBudget, `{"name":"kept"}`},
		{webhooksStateFile, "[webhooks]", webhooksFlashBudget, `{"id":"wh_kept","url":"https://hooks.example.invalid/k","events":["test.unfired"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			dir := useAutomationStateDir(t)
			logs := captureLog(t)
			doc := `{"version":1,"entries":[` + tc.entry + `]}`
			raw := []byte(doc + strings.Repeat(" ", tc.budget+1-len(doc)))
			writeRawStateFile(t, dir, tc.file, raw)
			newRouteTestBridge(t, Config{}).loadAutomationState()
			if _, ok := snapshotPresets()["kept"]; ok {
				t.Fatal("preset from an over-budget file was loaded")
			}
			if _, ok := snapshotWebhooks()["wh_kept"]; ok {
				t.Fatal("webhook from an over-budget file was loaded")
			}
			if got := logs.lines(tc.area); len(got) != 1 {
				t.Fatalf("%s log lines = %q, want exactly 1", tc.area, got)
			}
		})
	}
}
