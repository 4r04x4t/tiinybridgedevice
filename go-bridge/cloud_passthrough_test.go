package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const anthropicStreamFixture = "event: message_start\n" +
	"data: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"usage\":{\"input_tokens\":25,\"output_tokens\":1}}}\n\n" +
	"event: content_block_delta\n" +
	"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
	"event: message_delta\n" +
	"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":15}}\n\n" +
	"event: message_stop\n" +
	"data: {\"type\":\"message_stop\"}\n\n"

func cloudTokensOf(t *testing.T, bridge *Bridge) int64 {
	t.Helper()
	got, _ := bridge.tokens.SnapshotWithClients()["cloud_tokens"].(int64)
	return got
}

func TestCloudRouteNonCloudPathsStayLocal(t *testing.T) {
	cases := []struct {
		name   string
		tokens string
		budget string
		used   int64
	}{
		{name: "no cloud scope", tokens: "codex=tok:cloud=false"},
		{name: "budget used up", tokens: "codex=tok:cloud=true", budget: "10", used: 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.budget != "" {
				t.Setenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET", tc.budget)
			}
			var cloudHits, localHits atomic.Int32
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cloudHits.Add(1)
			}))
			defer cloud.Close()
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				localHits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer local.Close()
			bridge := newRouteTestBridge(t, Config{
				OpenAIUpstream:      local.URL + "/v1",
				ClientTokens:        tc.tokens,
				CloudOpenAIUpstream: cloud.URL,
				CloudOpenAIAPIKey:   "cloud-key",
			})
			if tc.used > 0 {
				bridge.tokens.RecordCloudUsage(tc.used, 0)
			}
			setTestRouteMode(t, bridge, "codex", routeModeCloud)

			rec := routeTestRequest(bridge, http.MethodPost, "/v1/files", "file-body", "tok")

			if rec.Code != http.StatusNoContent || localHits.Load() != 1 || cloudHits.Load() != 0 {
				t.Fatalf("upload = %d local=%d cloud=%d %s", rec.Code, localHits.Load(), cloudHits.Load(), rec.Body.String())
			}
		})
	}
}

func TestCloudRouteRecordsAnthropicStreamingUsage(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(anthropicStreamFixture))
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		ClientTokens:           "claude=tok:cloud=true",
		CloudAnthropicUpstream: cloud.URL,
		CloudAnthropicAPIKey:   "cloud-key",
	})
	setTestRouteMode(t, bridge, "claude", routeModeCloud)

	rec := routeTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages", `{"stream":true}`, "tok")

	if rec.Code != http.StatusOK {
		t.Fatalf("cloud stream = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudTokensOf(t, bridge); got != 40 {
		t.Fatalf("cloud tokens = %d, want 40 (25 input + 15 output)", got)
	}
}

func TestClaudeModelStreamRecordsCloudUsage(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(anthropicStreamFixture))
	}))
	defer cloud.Close()
	t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloud.URL)
	t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "upstream-test-key")
	bridge, err := newBridge(Config{
		BridgeToken:  "admin-secret",
		ClientTokens: "hybrid=tok:cloud=true",
		DefaultModel: "local-coder",
		Timeout:      2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := routeTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages",
		`{"model":"claude-sonnet-4-20250514","stream":true,"messages":[{"role":"user","content":"hi"}]}`, "tok")

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "message_stop") {
		t.Fatalf("claude stream = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudTokensOf(t, bridge); got != 40 {
		t.Fatalf("cloud tokens = %d, want 40", got)
	}
}
