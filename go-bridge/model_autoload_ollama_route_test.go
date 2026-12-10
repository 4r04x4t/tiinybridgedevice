package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A request on the Ollama route names an Ollama model, which the Tiiny model
// lists never know. It must reach the Ollama upstream: no model_not_found
// reply, no start and no unload_all on the Tiiny side.
func TestOllamaRouteForwardsModelsTheTiinyListsDoNotKnow(t *testing.T) {
	cases := []struct {
		name, host, path string
	}{
		{"path prefix", "", "/ollama/api/chat"},
		{"host subdomain", "ollama.tiiny.lan", "/api/chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := newAliasDevice()
			bridge := newAliasAutoloadBridge(t, device)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			body := `{"model":"qwen3:8b","messages":[{"role":"user","content":"hi"}]}`
			req := lanTestRequest(http.MethodPost, tc.path, strings.NewReader(body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			if tc.host != "" {
				req.Host = tc.host
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 from the Ollama upstream: %s", rec.Code, rec.Body.String())
			}
			if n := device.count("POST /api/chat"); n != 1 {
				t.Fatalf("forwarded /api/chat calls = %d, want 1 (calls %v)", n, device.calls)
			}
			if starts := device.startCalls(); len(starts) != 0 {
				t.Fatalf("Tiiny start calls = %v, want none for an Ollama model", starts)
			}
			if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
				t.Fatalf("unload_all calls = %d, want 0", n)
			}
		})
	}
}
