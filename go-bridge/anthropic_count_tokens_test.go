package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func postCountTokens(bridge *Bridge, ctx context.Context, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages/count_tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

// assertAnthropicErrorType checks the Anthropic error shape and its type.
func assertAnthropicErrorType(t *testing.T, raw []byte, wantType string) {
	t.Helper()
	var reply struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Type != "error" || reply.Error.Type != wantType || reply.Error.Message == "" {
		t.Fatalf("reply is not an Anthropic %s error: %s", wantType, raw)
	}
}

func TestCountTokensAnswersValidJSON(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	rec := postCountTokens(bridge, context.Background(), `{"messages":[{"role":"user","content":"hello world"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		InputTokens *int `json:"input_tokens"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.InputTokens == nil || *reply.InputTokens <= 0 {
		t.Fatalf("reply has no input_tokens: %s", rec.Body.String())
	}
}

func TestCountTokensRefusesInvalidJSONInTheAnthropicShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for _, body := range []string{`{"messages":`, `not json`, `[1,2]`, `"text"`} {
		rec := postCountTokens(bridge, context.Background(), body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%q: status = %d, want 400: %s", body, rec.Code, rec.Body.String())
		}
		assertAnthropicErrorType(t, rec.Body.Bytes(), "invalid_request_error")
	}
}

// count_tokens reads its body like /v1/messages does, so it waits for the
// body budget; a request that gives up while waiting is not read at all.
func TestCountTokensWaitsForTheBodyBudget(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := postCountTokens(bridge, ctx, `{"messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 while the budget cannot be had: %s", rec.Code, rec.Body.String())
	}
	assertAnthropicErrorType(t, rec.Body.Bytes(), "overloaded_error")
}

// count_tokens only needs to know the body is JSON; it must not decode it
// into a map, which costs many times the body size for small values.
func TestCountTokensDoesNotDecodeTheBody(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	body := `{"messages":[` + strings.Repeat(`{},`, 512*1024/3) + `{}]}`
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	rec := postCountTokens(bridge, context.Background(), body)
	runtime.ReadMemStats(&after)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// Reading the body and counting its tokens take about 2 MiB; decoding
	// the 174,000 empty objects took more than 6 MiB on 32-bit.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("count_tokens allocated %d bytes for a %d-byte body, want at most 4 MiB", allocated, len(body))
	}
}
