package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// countProxyReplyDecodes counts the full decodes of buffered proxy replies.
func countProxyReplyDecodes(t *testing.T) *int {
	t.Helper()
	count := 0
	previous := decodeProxyReply
	decodeProxyReply = func(raw []byte) (map[string]any, error) {
		count++
		return previous(raw)
	}
	t.Cleanup(func() { decodeProxyReply = previous })
	return &count
}

func longTextReply(contentBytes int) []byte {
	reply := map[string]any{
		"id":     "c1",
		"object": "chat.completion",
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": strings.Repeat("x", contentBytes)}}},
		"usage": map[string]any{"prompt_tokens": 7, "completion_tokens": 5, "total_tokens": 12},
	}
	raw, _ := json.Marshal(reply)
	return raw
}

// allocatedBytes returns the bytes allocated while fn runs.
func allocatedBytes(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// inspectReply runs the buffered-reply path of the proxy on reply for a
// request with tools: read, repair checks, normalisation and usage count.
func inspectReply(t *testing.T, bridge *Bridge, reply []byte) []byte {
	t.Helper()
	pipeline := &proxyPipeline{
		inferenceRequest: map[string]any{"model": "m", "tools": []any{map[string]any{"type": "function"}}},
		response: &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(bytes.NewReader(reply))},
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	raw, _, ok := bridge.readAndRepairProxyResponse(httptest.NewRecorder(), r, pipeline, "application/json", time.Now())
	if !ok {
		t.Fatal("reply was not inspected")
	}
	bridge.recordProxyJSONResponse(r, raw)
	return raw
}

func TestToolReplyIsDecodedOnceAndCountsUsage(t *testing.T) {
	const contentBytes = 1 << 20
	bridge := newRouteTestBridge(t, Config{})
	reply := longTextReply(contentBytes)
	decodes := countProxyReplyDecodes(t)

	// The reading itself is the same in every version: measure it apart.
	readOnly := allocatedBytes(func() {
		_, _ = io.ReadAll(io.LimitReader(bytes.NewReader(reply), maxProxyJSONResponseBytes+1))
	})
	var raw []byte
	total := allocatedBytes(func() { raw = inspectReply(t, bridge, reply) })
	inspection := int64(total) - int64(readOnly)

	if !bytes.Equal(raw, reply) {
		t.Fatal("a plain text reply to a tool request must be passed on unchanged")
	}
	// One decode copies the content once; every extra decode or copy adds
	// another megabyte.
	if limit := int64(2 * contentBytes); inspection > limit {
		t.Fatalf("inspecting a %d-byte reply allocated %d bytes, want at most %d", len(reply), inspection, limit)
	}
	if *decodes != 1 {
		t.Fatalf("reply decoded %d times, want 1", *decodes)
	}
	if stats := bridge.tokens.Snapshot(); stats["prompt_tokens"] != 7 || stats["completion_tokens"] != 5 || stats["total_tokens"] != 12 {
		t.Fatalf("usage = %v, want 7/5/12", stats)
	}
}

func TestUsageCountOfAPlainReplyDoesNotDecodeTheContent(t *testing.T) {
	const contentBytes = 1 << 20
	bridge := newRouteTestBridge(t, Config{})
	reply := longTextReply(contentBytes)
	decodes := countProxyReplyDecodes(t)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	allocated := allocatedBytes(func() { bridge.recordProxyJSONResponse(r, reply) })

	if *decodes != 0 {
		t.Fatalf("usage counting decoded the whole reply %d times", *decodes)
	}
	if allocated > contentBytes/4 {
		t.Fatalf("counting usage of a %d-byte reply allocated %d bytes", len(reply), allocated)
	}
	if stats := bridge.tokens.Snapshot(); stats["total_tokens"] != 12 || stats["requests_total"] != 1 {
		t.Fatalf("usage = %v, want total 12 and 1 request", stats)
	}
}

func TestReplyUsageMatchesTheFullDecode(t *testing.T) {
	cases := []string{
		`{"usage":{"prompt_tokens":3,"completion_tokens":4}}`,
		`{"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":9}}`,
		`{"prompt_eval_count":3,"eval_count":4}`,
		`{"prompt_eval_count":3}`,
		`{"eval_count":null}`,
		`{"usage":null,"eval_count":2}`,
		`{"usage":5,"prompt_eval_count":2}`,
		`{"usage":"x"}`,
		`{"choices":[]}`,
		`[1,2]`,
		`not json`,
		`{"usage":{"prompt_tokens":1},"usage":{"prompt_tokens":2}}`,
	}
	for _, reply := range cases {
		want := &TokenStats{}
		want.RecordClientUsageFromBytes("c", []byte(reply))
		got := &TokenStats{}
		recordReplyUsage(got, "c", []byte(reply))
		if w, g := want.SnapshotWithClients(), got.SnapshotWithClients(); !reflect.DeepEqual(w, g) {
			t.Errorf("%s: got %v, want %v", reply, g, w)
		}
	}
}

func TestStructuredToolReplyIsDecodedOnce(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"answer\":\"ok\"}"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(upstream.Close)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})
	decodes := countProxyReplyDecodes(t)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hi"}],` +
		`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],` +
		`"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":{"type":"object","required":["answer"]}}}}`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if *decodes != 1 {
		t.Fatalf("reply decoded %d times for the tool and schema checks, want 1", *decodes)
	}
}
