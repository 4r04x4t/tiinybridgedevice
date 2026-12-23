package main

import (
	"encoding/json"
	"io"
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
				bridge.tokens.RecordClientCloudUsage("", tc.used, 0)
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
	// claude-* models leave the bridge only for a client in auto or cloud mode.
	setTestRouteMode(t, bridge, "hybrid", routeModeAuto)

	rec := routeTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages",
		`{"model":"claude-sonnet-4-20250514","stream":true,"messages":[{"role":"user","content":"hi"}]}`, "tok")

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "message_stop") {
		t.Fatalf("claude stream = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudTokensOf(t, bridge); got != 40 {
		t.Fatalf("cloud tokens = %d, want 40", got)
	}
}

func TestCloudRouteAsksOpenAIForStreamUsage(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantRewrite bool
		wantTokens  int64
	}{
		{name: "stream without options", body: `{"model":"m","stream":true,"messages":[{"role":"user","content":"a<b"}]}`, wantRewrite: true, wantTokens: 12},
		{name: "stream with other options", body: `{"model":"m","stream":true,"stream_options":{"extra":1}}`, wantRewrite: true, wantTokens: 12},
		{name: "stream with null options", body: `{"model":"m","stream":true,"stream_options":null}`, wantRewrite: true, wantTokens: 12},
		{name: "not streaming", body: `{"model":"m","stream":false}`},
		{name: "not json", body: `not json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []byte
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen, _ = io.ReadAll(r.Body)
				if int64(len(seen)) != r.ContentLength {
					t.Errorf("content length = %d, body = %d bytes", r.ContentLength, len(seen))
				}
				if !tc.wantRewrite {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"choices":[]}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n"))
			}))
			defer cloud.Close()
			bridge := newRouteTestBridge(t, Config{
				ClientTokens:        "codex=tok:cloud=true",
				CloudOpenAIUpstream: cloud.URL,
				CloudOpenAIAPIKey:   "cloud-key",
			})
			setTestRouteMode(t, bridge, "codex", routeModeCloud)

			rec := routeTestRequest(bridge, http.MethodPost, "/v1/chat/completions", tc.body, "tok")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
			}
			if !tc.wantRewrite {
				if string(seen) != tc.body {
					t.Fatalf("body was changed: %s", seen)
				}
				return
			}
			var sent struct {
				Model         string         `json:"model"`
				Stream        bool           `json:"stream"`
				StreamOptions map[string]any `json:"stream_options"`
				Messages      []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(seen, &sent); err != nil {
				t.Fatalf("upstream body is not JSON: %v: %s", err, seen)
			}
			if sent.Model != "m" || !sent.Stream || sent.StreamOptions["include_usage"] != true {
				t.Fatalf("upstream body = %s", seen)
			}
			if strings.Contains(tc.body, "extra") && sent.StreamOptions["extra"] != float64(1) {
				t.Fatalf("existing stream option lost: %s", seen)
			}
			if len(sent.Messages) == 1 && sent.Messages[0].Content != "a<b" {
				t.Fatalf("message content changed: %s", seen)
			}
			if got := cloudTokensOf(t, bridge); got != tc.wantTokens {
				t.Fatalf("cloud tokens = %d, want %d", got, tc.wantTokens)
			}
		})
	}
}

func TestCloudRouteRecordsResponsesStreamUsage(t *testing.T) {
	cases := []struct {
		name       string
		outputSize int
	}{
		{name: "short completed event", outputSize: 10},
		{name: "completed event longer than the line buffer", outputSize: 5 * maxCloudUsageLineBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := `data: {"type":"response.completed","response":{"output_text":"` + strings.Repeat("x", tc.outputSize) +
				`","usage":{"input_tokens":9,"input_tokens_details":{"cached_tokens":0},"output_tokens":4,"total_tokens":13},"metadata":{}}}` + "\n\n"
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"response.created\",\"response\":{\"usage\":null}}\n\n" + event))
			}))
			defer cloud.Close()
			bridge := newRouteTestBridge(t, Config{
				ClientTokens:        "codex=tok:cloud=true",
				CloudOpenAIUpstream: cloud.URL,
				CloudOpenAIAPIKey:   "cloud-key",
			})
			setTestRouteMode(t, bridge, "codex", routeModeCloud)

			rec := routeTestRequest(bridge, http.MethodPost, "/v1/responses", `{"stream":true}`, "tok")

			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "response.completed") {
				t.Fatalf("status = %d", rec.Code)
			}
			if got := cloudTokensOf(t, bridge); got != 13 {
				t.Fatalf("cloud tokens = %d, want 13", got)
			}
		})
	}
}

func TestCloudUsageRecorderKeepsBoundedLine(t *testing.T) {
	recorder := &cloudUsageLineRecorder{}
	chunk := []byte(strings.Repeat("y", 4096))
	for i := 0; i < 256; i++ {
		_, _ = recorder.Write(chunk)
	}
	if len(recorder.line) > 2*maxCloudUsageLineBytes || cap(recorder.line) > 8*maxCloudUsageLineBytes {
		t.Fatalf("line buffer grew to len=%d cap=%d", len(recorder.line), cap(recorder.line))
	}
	_, _ = recorder.Write([]byte(`,"usage":{"prompt_tokens":3,"completion_tokens":2}}` + "\n"))
	if !recorder.found || recorder.inputTokens != 3 || recorder.outputTokens != 2 {
		t.Fatalf("tail usage = found:%v in:%d out:%d", recorder.found, recorder.inputTokens, recorder.outputTokens)
	}
	if len(recorder.line) != 0 || recorder.truncated {
		t.Fatalf("recorder not reset after newline")
	}
}

func TestCloudUsageCountsAnthropicCacheTokens(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantIn  int64
		wantOut int64
	}{
		{
			name:    "message_start with cache write and read",
			payload: `data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000,"output_tokens":1}}}`,
			wantIn:  1110, wantOut: 1,
		},
		{
			name:    "non-streaming message",
			payload: `{"type":"message","usage":{"input_tokens":4,"cache_read_input_tokens":50,"output_tokens":6}}`,
			wantIn:  54, wantOut: 6,
		},
		{
			name:    "openai cached tokens are already inside prompt_tokens",
			payload: `{"usage":{"prompt_tokens":20,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":15}}}`,
			wantIn:  20, wantOut: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inTok, outTok, ok := parseCloudUsage([]byte(tc.payload))
			if !ok || inTok != tc.wantIn || outTok != tc.wantOut {
				t.Fatalf("usage = %d/%d ok=%v, want %d/%d", inTok, outTok, ok, tc.wantIn, tc.wantOut)
			}
		})
	}
}

func TestClaudeModelJSONRecordsCacheTokens(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"message","content":[],"usage":{"input_tokens":5,"cache_creation_input_tokens":20,"cache_read_input_tokens":70,"output_tokens":5}}`))
	}))
	defer cloud.Close()
	t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloud.URL)
	t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "upstream-test-key")
	bridge, err := newBridge(Config{
		BridgeToken:    "admin-secret",
		ClientTokens:   "hybrid=tok:cloud=true",
		DefaultModel:   "local-coder",
		Timeout:        2 * time.Second,
		routeStatePath: t.TempDir() + "/routes.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	// claude-* models leave the bridge only for a client in auto or cloud mode.
	setTestRouteMode(t, bridge, "hybrid", routeModeAuto)

	rec := routeTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages",
		`{"model":"claude-sonnet-4-20250514","messages":[{"role":"user","content":"hi"}]}`, "tok")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudTokensOf(t, bridge); got != 100 {
		t.Fatalf("cloud tokens = %d, want 100", got)
	}
}

// Claude Code sends body fields that the Anthropic API accepts only together
// with their anthropic-beta header, and reads the rate limits from the reply.
// Route modes auto and cloud take different code paths to the same API: both
// must carry these headers.
func TestAnthropicCloudRoutesKeepProtocolHeaders(t *testing.T) {
	betas := []string{"claude-code-20250219,context-management-2025-06-27", "prompt-caching-2024-07-31"}
	for _, mode := range []string{routeModeAuto, routeModeCloud} {
		t.Run(mode, func(t *testing.T) {
			sent := make(chan http.Header, 1)
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent <- r.Header
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("anthropic-ratelimit-requests-remaining", "7")
				w.Header().Set("Set-Cookie", "session=cloud")
				_, _ = w.Write([]byte(`{"type":"message","content":[],"usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			defer cloud.Close()
			t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloud.URL)
			t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "upstream-test-key")
			bridge := newRouteTestBridge(t, Config{
				ClientTokens:           "claude=tok:cloud=true",
				CloudAnthropicUpstream: cloud.URL,
				CloudAnthropicAPIKey:   "upstream-test-key",
			})
			setTestRouteMode(t, bridge, "claude", mode)
			req := lanTestRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(
				`{"model":"claude-sonnet-4-20250514","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Authorization", "Bearer tok")
			for _, beta := range betas {
				req.Header.Add("anthropic-beta", beta)
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			got := <-sent
			if want := strings.Join(betas, "|"); strings.Join(got.Values("anthropic-beta"), "|") != want {
				t.Errorf("the cloud got anthropic-beta = %q, want %q", got.Values("anthropic-beta"), betas)
			}
			if got.Get("Authorization") != "" || got.Get("x-api-key") != "upstream-test-key" {
				t.Errorf("the cloud got credentials %q and %q", got.Get("Authorization"), got.Get("x-api-key"))
			}
			if remaining := rec.Header().Get("anthropic-ratelimit-requests-remaining"); remaining != "7" {
				t.Errorf("the client got anthropic-ratelimit-requests-remaining = %q, want 7", remaining)
			}
			if cookie := rec.Header().Get("Set-Cookie"); cookie != "" {
				t.Errorf("the reply passed on Set-Cookie %q", cookie)
			}
		})
	}
}
