package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// --max-output-tokens keeps one client from holding the only inference slot
// with a very long reply. It must hold on the Anthropic route as it does on
// /v1/chat/completions.
func TestAnthropicRequestsObeyTheOutputCap(t *testing.T) {
	cases := []struct {
		name, maxTokens string
		cap             int
		want            float64
	}{
		{"above the cap", `"max_tokens":32000,`, 100, 100},
		{"above the cap and past 32 bits", `"max_tokens":4294967301,`, 100, 100},
		{"below the cap", `"max_tokens":40,`, 100, 40},
		{"not set", ``, 100, 100},
		{"no cap configured", `"max_tokens":32000,`, 0, 32000},
	}
	for _, tc := range cases {
		for _, path := range []string{"/v1/chat/completions", "/anthropic/v1/messages"} {
			t.Run(tc.name+" on "+path, func(t *testing.T) {
				sent := make(chan []byte, 1)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						raw, _ := io.ReadAll(r.Body)
						sent <- raw
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
				}))
				defer upstream.Close()
				bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", OfflineMode: true, MaxOutputTokens: tc.cap})

				rec := serveBridge(bridge, http.MethodPost, path,
					`{"model":"local-model",`+tc.maxTokens+`"messages":[{"role":"user","content":"hello"}]}`)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				var forwarded map[string]any
				if err := json.Unmarshal(<-sent, &forwarded); err != nil {
					t.Fatal(err)
				}
				if forwarded["max_tokens"] != tc.want {
					t.Errorf("the model server got max_tokens = %v, want %v", forwarded["max_tokens"], tc.want)
				}
			})
		}
	}
}
