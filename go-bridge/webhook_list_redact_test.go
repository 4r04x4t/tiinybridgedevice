package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A webhook URL may carry credentials in its user-info part. The list reply
// and the load log lines never show them; only the 0600 state file holds the
// full URL, which delivery needs.
func TestWebhookListHidesURLCredentials(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	userSecret := "hookuser:" + "placeholder-" + "pw"
	tokenOnly := "placeholder-" + "token-as-user"
	urls := map[string]string{
		"wh_pass":  "https://" + userSecret + "@hooks.example.invalid/a",
		"wh_token": "https://" + tokenOnly + "@hooks.example.invalid/b",
		"wh_plain": "https://hooks.example.invalid/c?x=1",
	}
	for id, target := range urls {
		body, _ := json.Marshal(map[string]any{"id": id, "url": target, "events": unfiredEvents})
		automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", string(body))
	}

	rec := authTestRequest(bridge, http.MethodGet, "/router/webhooks", "", automationTestToken, lanTestRemoteAddr)
	listed := rec.Body.String()
	for _, secret := range []string{"placeholder-pw", tokenOnly} {
		if strings.Contains(listed, secret) {
			t.Fatalf("list reply shows a URL credential: %s", listed)
		}
	}
	if !strings.Contains(listed, "hooks.example.invalid/c?x=1") {
		t.Fatalf("list reply changed a URL without credentials: %s", listed)
	}

	saved, err := os.ReadFile(filepath.Join(dir, webhooksStateFile))
	if err != nil || !strings.Contains(string(saved), "placeholder-pw") {
		t.Fatalf("state file lost the full URL needed for delivery (err %v)", err)
	}
	webhooksMu.Lock()
	full := webhookStore["wh_pass"].URL
	webhooksMu.Unlock()
	if full != urls["wh_pass"] {
		t.Fatalf("stored URL = %q, want the full URL for delivery", full)
	}

	logs := captureLog(t)
	writeStateFile(t, dir, webhooksStateFile, automationStateVersion, []any{
		map[string]any{"id": "wh_lan", "url": "http://" + userSecret + "@192.168.1.20/hook", "events": unfiredEvents},
	})
	newRouteTestBridge(t, Config{}).loadAutomationState()
	for _, line := range logs.lines("") {
		if strings.Contains(line, "placeholder-pw") {
			t.Fatalf("log line shows a URL credential: %s", line)
		}
	}
}
