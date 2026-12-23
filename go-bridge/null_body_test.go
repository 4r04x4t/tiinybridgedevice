package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// "null" is valid JSON and decodes into a nil map. Filling in the default
// model then panicked, and the client got 500 panic_recovered.
func TestNullChatBodyDoesNotPanic(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"messages is required","type":"invalid_request_error","code":"bad_request"}}`))
	}))
	t.Cleanup(device.Close)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/anthropic/v1/messages", "/ollama/api/chat"} {
		t.Run(path, func(t *testing.T) {
			bridge := newRouteTestBridge(t, Config{
				DefaultModel: "model-a", ResponsesMode: "translate",
				DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: device.URL + "/v1", OllamaUp: device.URL, AnthropicUp: device.URL,
			})
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, lanTestRequest(http.MethodPost, path, strings.NewReader("null")))
			if rec.Code < 400 || rec.Code >= 500 {
				t.Fatalf("status = %d, want a 4xx: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
