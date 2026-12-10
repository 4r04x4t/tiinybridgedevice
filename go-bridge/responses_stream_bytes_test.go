package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// recordedChatStream is an upstream chat-completions stream with every odd
// shape the adapter tolerates: llama.cpp timings, tool calls whose index is
// 0, 0.0 or huge, object arguments, array content, choices as an object,
// numeric finish reasons, float usage counts, comments and broken JSON.
var recordedChatStream = strings.Join([]string{
	`: keep-alive comment`,
	`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Hello <b> & \"world\" é"}}],"timings":{"prompt_n":3,"prompt_ms":1.5,"predicted_n":2,"predicted_ms":7.25,"predicted_per_second":12.5}}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"content":["array","content"],"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0.0,"function":{"arguments":"{\"path\":"}}]}}]}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]}}]}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1e30,"id":7,"function":{"name":"grep","arguments":{"pattern":"x"}}}]}}]}`,
	`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"function":{"name":"list_dir","arguments":"{}"}}, 5, "x"]}}]}`,
	`data: {not json`,
	`data: [1,2]`,
	`data: null`,
	`data: {"choices":{"index":0},"usage":{"prompt_tokens":4.0,"completion_tokens":6}}`,
	`data: {"choices":[{"index":0,"delta":"text","finish_reason":7}]}`,
	`data: {"choices":[{"index":0,"delta":{"content":" more"},"finish_reason":null}]}`,
	`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	`data: {"choices":[],"usage":{"prompt_tokens":11.0,"completion_tokens":5.0,"total_tokens":0}}`,
	`event: ignored`,
	`data: [DONE]`,
	`data: {"choices":[{"delta":{"content":"after done"}}]}`,
}, "\n") + "\n"

var responsesRandomIDs = regexp.MustCompile(`\b(resp|msg|fc|call)_[0-9a-f]{24}\b`)
var responsesCreatedAt = regexp.MustCompile(`"created_at":\d+`)

// normalizeResponsesSSE replaces the random item IDs and the creation time,
// so two runs of the same stream compare byte for byte.
func normalizeResponsesSSE(out string) string {
	seen := map[string]string{}
	out = responsesRandomIDs.ReplaceAllStringFunc(out, func(id string) string {
		if _, ok := seen[id]; !ok {
			seen[id] = fmt.Sprintf("%s_%d", id[:strings.IndexByte(id, '_')], len(seen))
		}
		return seen[id]
	})
	return responsesCreatedAt.ReplaceAllString(out, `"created_at":0`)
}

func runRecordedResponsesStream(t *testing.T, upstream string) string {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	stream := newResponsesStream(rec, "test-model")
	stream.sendOpening()
	if failure, cause := bridge.pumpResponsesStream(req, stream, strings.NewReader(upstream)); cause != nil {
		stream.sendFailed(failure)
	} else {
		stream.sendClosing()
	}
	return normalizeResponsesSSE(rec.Body.String())
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// The SSE bytes the adapter writes for a recorded stream are pinned by hash:
// they were recorded with the map-based chunk decoder, and the typed decoder
// must write exactly the same events.
func TestResponsesStreamBytesMatchRecording(t *testing.T) {
	cases := []struct {
		name, upstream, want string
	}{
		{"complete", recordedChatStream, "578f5f357c3ba4d0a9f6a6b234b2e3cba62d787371f599503570ae937ac84cfc"},
		{"truncated", strings.Join(strings.SplitAfter(recordedChatStream, "\n")[:7], ""), "2a358a4b88037975ee89a945ab992bf82f3c02a939906d80f3d3042d3f494146"},
	}
	for _, tc := range cases {
		got := runRecordedResponsesStream(t, tc.upstream)
		if sum := sha256Hex(got); sum != tc.want {
			t.Errorf("%s: SSE output hash = %s, want %s\n%s", tc.name, sum, tc.want, got)
		}
	}
}

func TestResponsesChatMessageReplayBytesMatchRecording(t *testing.T) {
	rec := httptest.NewRecorder()
	stream := newResponsesStream(rec, "test-model")
	stream.sendOpening()
	stream.handleChatMessage(map[string]any{
		"content": "Plain <answer>",
		"tool_calls": []any{
			map[string]any{"id": "call_x", "function": map[string]any{"name": "read_file", "arguments": map[string]any{"path": "b.go"}}},
			"not a tool call",
			map[string]any{"function": map[string]any{"name": "git_log", "arguments": `{"limit":3}`}},
		},
	})
	stream.usage = responsesStreamUsage(map[string]any{"prompt_tokens": 2.0, "completion_tokens": 3.0})
	stream.sendClosing()
	got := normalizeResponsesSSE(rec.Body.String())
	if sum := sha256Hex(got); sum != "28e81b6b4f9b7a79e3ff2f829dcc07ff94f64a8836ce65a317bd35480ef088d3" {
		t.Errorf("replay SSE output hash = %s\n%s", sum, got)
	}
}
