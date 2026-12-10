package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func listedWebhookURLs(t *testing.T, bridge *Bridge) map[string]string {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodGet, "/router/webhooks", "", automationTestToken, lanTestRemoteAddr)
	var reply struct {
		Webhooks []WebhookSub `json:"webhooks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("list reply: %v: %s", err, rec.Body.String())
	}
	out := make(map[string]string, len(reply.Webhooks))
	for _, sub := range reply.Webhooks {
		out[sub.ID] = sub.URL
	}
	return out
}

// The URL check trims surrounding spaces, so the API accepts such a URL; it
// is stored, listed, saved and loaded trimmed, never as "[unparsable url]"
// and never in a form that delivery could not parse.
func TestWebhookURLIsStoredAndListedTrimmed(t *testing.T) {
	dir := useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	const want = "https://hooks.example.invalid/space"
	rec := authTestRequest(bridge, http.MethodPost, "/router/webhooks",
		`{"id":"wh_space","url":"  `+want+`\t","events":["test.unfired"]}`, automationTestToken, lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var created WebhookSub
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.URL != want {
		t.Fatalf("POST reply url = %q (err %v), want %q", created.URL, err, want)
	}
	if got := snapshotWebhooks()["wh_space"].URL; got != want {
		t.Fatalf("stored url = %q, want %q", got, want)
	}
	if got := listedWebhookURLs(t, bridge)["wh_space"]; got != want {
		t.Fatalf("listed url = %q, want %q", got, want)
	}

	writeStateFile(t, dir, webhooksStateFile, automationStateVersion, []any{
		map[string]any{"id": "wh_hand", "url": " " + want + "/hand ", "events": unfiredEvents},
	})
	newRouteTestBridge(t, Config{}).loadAutomationState()
	if got := snapshotWebhooks()["wh_hand"].URL; got != want+"/hand" {
		t.Fatalf("loaded url = %q, want it trimmed", got)
	}
}

// A URL of only spaces is the missing URL it looks like.
func TestWebhookBlankURLIsRequired(t *testing.T) {
	useAutomationStateDir(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: automationTestToken})
	rec := authTestRequest(bridge, http.MethodPost, "/router/webhooks", `{"url":"   "}`, automationTestToken, lanTestRemoteAddr)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "webhook_url_required")
}

// The list helper copes with stray spaces too, for a URL stored by an
// older build.
func TestRedactURLUserInfoIgnoresSurroundingSpaces(t *testing.T) {
	cases := map[string]string{
		" https://hooks.example.invalid/x ":            "https://hooks.example.invalid/x",
		"\thttps://user@hooks.example.invalid/y":       "https://xxxxx@hooks.example.invalid/y",
		"https://hooks.example.invalid/z?q=1":          "https://hooks.example.invalid/z?q=1",
		"https://a" + ":" + "b@hooks.example.invalid/": "https://xxxxx@hooks.example.invalid/",
	}
	for in, want := range cases {
		if got := redactURLUserInfo(in); got != want {
			t.Errorf("redactURLUserInfo(%q) = %q, want %q", in, got, want)
		}
	}
}
