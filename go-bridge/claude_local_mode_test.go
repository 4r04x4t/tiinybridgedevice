package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type claudeRouteFixture struct {
	bridge    *Bridge
	cloudHits *atomic.Int32
	localHits *atomic.Int32
}

func newClaudeRouteFixture(t *testing.T) claudeRouteFixture {
	t.Helper()
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_cloud","type":"message","role":"assistant","content":[{"type":"text","text":"from cloud"}],"usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	t.Cleanup(cloud.Close)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"role":"assistant","content":"from local"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	t.Cleanup(local.Close)
	t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloud.URL)
	t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "upstream-test-key")
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "claude=claude-token:cloud=true",
		// Route mode "cloud" uses the general cloud passthrough, which reads
		// its upstream from the configuration rather than the environment.
		CloudAnthropicUpstream: cloud.URL,
		CloudAnthropicAPIKey:   "upstream-test-key",
		OpenAIUpstream:         local.URL + "/v1",
		DefaultModel:           "local-coder",
		Timeout:                2 * time.Second,
	})
	return claudeRouteFixture{bridge: bridge, cloudHits: &cloudHits, localHits: &localHits}
}

func (f claudeRouteFixture) ask(model string) *httptest.ResponseRecorder {
	body := `{"model":"` + model + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	return authTestRequest(f.bridge, http.MethodPost, "/anthropic/v1/messages", body, "claude-token", "192.168.1.130:40000")
}

func TestClaudeModelsStayHomeInLocalRouteMode(t *testing.T) {
	fixture := newClaudeRouteFixture(t)

	rec := fixture.ask("claude-sonnet-4-20250514")

	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "permission_error") || !strings.Contains(rec.Body.String(), "local") {
		t.Fatalf("claude model in local mode = %d %s", rec.Code, rec.Body.String())
	}
	if got := fixture.cloudHits.Load(); got != 0 {
		t.Fatalf("a client in local route mode reached the cloud %d time(s)", got)
	}
}

func TestClaudeModelsUseTheCloudOnlyInAutoOrCloudMode(t *testing.T) {
	for _, mode := range []string{routeModeAuto, routeModeCloud} {
		t.Run(mode, func(t *testing.T) {
			fixture := newClaudeRouteFixture(t)
			setTestRouteMode(t, fixture.bridge, "claude", mode)

			rec := fixture.ask("claude-sonnet-4-20250514")

			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "from cloud") || fixture.cloudHits.Load() != 1 {
				t.Fatalf("mode %s: %d %s (cloud hits %d)", mode, rec.Code, rec.Body.String(), fixture.cloudHits.Load())
			}
		})
	}
}

func TestClaudeAliasIsServedLocallyInLocalMode(t *testing.T) {
	fixture := newClaudeRouteFixture(t)
	if err := fixture.bridge.routes.SetAliases("claude", map[string]string{"claude-*": "local-coder"}); err != nil {
		t.Fatal(err)
	}

	rec := fixture.ask("claude-sonnet-4-20250514")

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "from local") {
		t.Fatalf("aliased claude model = %d %s", rec.Code, rec.Body.String())
	}
	if fixture.cloudHits.Load() != 0 || fixture.localHits.Load() == 0 {
		t.Fatalf("cloud hits %d, local hits %d; want a local answer only", fixture.cloudHits.Load(), fixture.localHits.Load())
	}
}

func TestExactAliasBeatsAWildcard(t *testing.T) {
	store := newClientRouteStore()
	if err := store.SetAliases("codex", map[string]string{"gpt-4*": "wild-model", "gpt-4": "exact-model", "gpt-4o-mini*": "mini-model"}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"gpt-4": "exact-model", "gpt-4-turbo": "wild-model", "gpt-4o-mini-2024": "mini-model", "other": "other"}
	for model, want := range cases {
		if got, _ := store.ResolveAlias("codex", model); got != want {
			t.Errorf("ResolveAlias(%q) = %q, want %q", model, got, want)
		}
	}
}
