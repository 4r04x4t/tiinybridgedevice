package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
)

func snapshotWebhooks() map[string]WebhookSub {
	webhooksMu.Lock()
	defer webhooksMu.Unlock()
	out := make(map[string]WebhookSub, len(webhookStore))
	for k, v := range webhookStore {
		out[k] = v
	}
	return out
}

// Webhooks added and removed through the API are on disk in a 0600 file, and
// a restarted bridge loads exactly the same subscriptions.
func TestWebhooksSurviveRestart(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})

	automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", `{"id":"wh_keep","url":"https://hooks.example.invalid/keep","events":["test.unfired","test.other"]}`)
	automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", `{"id":"wh_gone","url":"https://hooks.example.invalid/gone","events":["test.unfired"]}`)
	automationAdminCall(t, bridge, http.MethodPost, "/router/webhooks", `{"url":"https://hooks.example.invalid/generated","events":["test.unfired"]}`)
	automationAdminCall(t, bridge, http.MethodDelete, "/router/webhooks?id=wh_gone", "")
	want := snapshotWebhooks()
	if len(want) != 2 {
		t.Fatalf("before restart %d webhooks, want 2: %+v", len(want), want)
	}
	assertPrivateFileMode(t, filepath.Join(dir, webhooksStateFile))

	webhooksMu.Lock()
	webhookStore = map[string]WebhookSub{}
	webhooksMu.Unlock()
	newRouteTestBridge(t, Config{BridgeToken: automationTestToken}).loadAutomationState()

	if got := snapshotWebhooks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restart webhooks = %+v, want %+v", got, want)
	}
}

// Entries the API would refuse (no URL, not http/https, a private address
// under the default SSRF policy, larger than the body cap, duplicates, over
// the 16-webhook cap) are dropped on load.
func TestWebhookStateDropsEntriesTheAPIRefuses(t *testing.T) {
	dir := useAutomationStateDir(t)
	logs := captureLog(t)
	entries := []any{
		map[string]any{"id": "wh_nourl", "events": unfiredEvents},
		map[string]any{"id": "wh_ftp", "url": "ftp://hooks.example.invalid/x", "events": unfiredEvents},
		map[string]any{"id": "wh_lan", "url": "http://192.168.1.20/hook", "events": unfiredEvents},
		map[string]any{"id": "wh_loop", "url": "http://127.0.0.1:8080/hook", "events": unfiredEvents},
		map[string]any{"id": "wh_big", "url": "https://hooks.example.invalid/x", "events": bigEventList()},
		map[string]any{"id": "wh_dup", "url": "https://hooks.example.invalid/first", "events": unfiredEvents},
		map[string]any{"id": "wh_dup", "url": "https://hooks.example.invalid/second", "events": unfiredEvents},
	}
	for i := 0; i < maxWebhooks+4; i++ {
		entries = append(entries, map[string]any{"id": fmt.Sprintf("wh_%02d", i), "url": "https://hooks.example.invalid/n"})
	}
	writeStateFile(t, dir, webhooksStateFile, automationStateVersion, entries)

	newRouteTestBridge(t, Config{}).loadAutomationState()

	got := snapshotWebhooks()
	if len(got) != maxWebhooks {
		t.Fatalf("loaded %d webhooks, want the cap %d", len(got), maxWebhooks)
	}
	if got["wh_dup"].URL != "https://hooks.example.invalid/first" {
		t.Fatalf("duplicate id: kept %q, want the first entry", got["wh_dup"].URL)
	}
	for _, id := range []string{"wh_nourl", "wh_ftp", "wh_lan", "wh_loop", "wh_big", "wh_15"} {
		if _, ok := got[id]; ok {
			t.Errorf("webhook %q was loaded, want it dropped", id)
		}
	}
	if len(logs.lines("[webhooks] dropping saved entry")) == 0 {
		t.Fatal("no drop line logged")
	}
}

// With --allow-private-urls the API accepts a LAN receiver, so the loader
// keeps it too: load rules follow the running configuration.
func TestWebhookStateFollowsAllowPrivateURLs(t *testing.T) {
	dir := useAutomationStateDir(t)
	writeStateFile(t, dir, webhooksStateFile, automationStateVersion, []any{
		map[string]any{"id": "wh_lan", "url": "http://192.168.1.20/hook", "events": unfiredEvents},
	})
	newRouteTestBridge(t, Config{AllowPrivateURLs: true}).loadAutomationState()
	if _, ok := snapshotWebhooks()["wh_lan"]; !ok {
		t.Fatal("LAN webhook dropped although private URLs are allowed")
	}
}

// A corrupt or wrong-version file is ignored with one log line.
func TestWebhookStateIgnoresBadFiles(t *testing.T) {
	cases := map[string][]byte{
		"corrupt":       []byte(`{"version":1,"entries":[{"id":"x","url":`),
		"wrong version": []byte(`{"version":2,"entries":[]}`),
		"not an object": []byte(`[1,2,3]`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			dir := useAutomationStateDir(t)
			logs := captureLog(t)
			writeRawStateFile(t, dir, webhooksStateFile, raw)
			newRouteTestBridge(t, Config{}).loadAutomationState()
			if got := snapshotWebhooks(); len(got) != 0 {
				t.Fatalf("webhooks = %+v, want none", got)
			}
			if got := logs.lines("[webhooks]"); len(got) != 1 {
				t.Fatalf("[webhooks] log lines = %q, want exactly 1", got)
			}
		})
	}
}

func bigEventList() []string {
	events := make([]string, 0, maxWebhookBytes/8)
	for i := 0; i < cap(events); i++ {
		events = append(events, "event.x")
	}
	return events
}

// unfiredEvents subscribes test webhooks to an event nothing fires, so a
// batch that another test left running cannot deliver to them (delivery to
// an example.invalid host would trip the network guard).
var unfiredEvents = []string{"test.unfired"}
