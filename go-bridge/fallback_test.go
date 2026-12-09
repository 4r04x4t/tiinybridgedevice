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

func TestFallbackChainRetriesOnce(t *testing.T) {
	var primaryCalls, fallbackCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Model {
		case "large":
			primaryCalls.Add(1)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "out of memory"}})
		case "small":
			fallbackCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		default:
			t.Errorf("unexpected model %q", body.Model)
		}
	}))
	defer upstream.Close()

	bridge, err := newBridge(Config{
		OpenAIUpstream: upstream.URL + "/v1",
		AnthropicUp:    upstream.URL,
		OllamaUp:       upstream.URL,
		FallbackChain:  "large > small",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"large","stream":true}`))
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || primaryCalls.Load() != 1 || fallbackCalls.Load() != 1 {
		t.Fatalf("fallback result status=%d primary=%d fallback=%d body=%s", rec.Code, primaryCalls.Load(), fallbackCalls.Load(), rec.Body.String())
	}
	if got := rec.Header().Get("X-Tiiny-Served-By"); got != "local:small" {
		t.Fatalf("served-by = %q", got)
	}
}

func TestFallbackResponseClassification(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{name: "busy", status: 529, want: true},
		{name: "oom", status: http.StatusServiceUnavailable, body: `{"message":"out of memory"}`, want: true},
		{name: "unloading", status: http.StatusConflict, body: `{"error":"model unloading"}`, want: true},
		{name: "ordinary error", status: http.StatusBadRequest, body: `invalid request`, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: test.status,
				Body:       io.NopCloser(strings.NewReader(test.body)),
			}
			got, err := isFallbackResponse(resp)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("isFallbackResponse = %v, want %v", got, test.want)
			}
		})
	}
}

func TestNextFallbackModelIsLongestConfiguredChainOrder(t *testing.T) {
	next, ok := nextFallbackModel("first > second > third", "first")
	if !ok || next != "second" {
		t.Fatalf("next = %q, %v", next, ok)
	}
	next, ok = nextFallbackModel("first > second > third", "third")
	if ok || next != "" {
		t.Fatalf("terminal next = %q, %v", next, ok)
	}
}
