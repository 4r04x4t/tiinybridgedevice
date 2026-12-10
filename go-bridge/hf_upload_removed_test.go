//go:build !mips && !mipsle

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// pull-url never pulled anything. It must say so instead of answering 202,
// and it must not contact the given URL or start OpenWebUI for nothing.
func TestRouterHFOllamaPullURLIsHonestlyNotImplemented(t *testing.T) {
	var contacted atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Add(1)
	}))
	defer target.Close()
	bridge := newRouteTestBridge(t, Config{AllowPrivateURLs: true, DeviceIP: strings.TrimPrefix(target.URL, "http://")})

	rec := serveHandler(bridge.handleRouterHFOllamaPullURL, http.MethodPost, "/router/hf/ollama/pull-url",
		`{"url":"`+target.URL+`/model.gguf","model":"some-model"}`)
	assertOpenAIErrorReply(t, rec, http.StatusNotImplemented, "not_implemented")
	for _, misleading := range []string{"validated", "hf-upload", "9891"} {
		if strings.Contains(rec.Body.String(), misleading) {
			t.Fatalf("reply still contains %q: %s", misleading, rec.Body.String())
		}
	}
	if contacted.Load() != 0 {
		t.Fatalf("an unimplemented endpoint made %d outbound requests", contacted.Load())
	}

	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterHFOllamaPullURL, http.MethodGet, "/router/hf/ollama/pull-url", ``), http.StatusMethodNotAllowed, "method_not_allowed")
	assertOpenAIErrorReply(t, serveHandler(bridge.handleRouterHFOllamaPullURL, http.MethodPost, "/router/hf/ollama/pull-url", `{}`), http.StatusBadRequest, "invalid_json")
}

// hf-upload posted to /webapp/9891/..., which the bridge refuses by design.
// It must fail at once, before reading a multi-gigabyte file.
func TestCLIHFUploadFailsImmediately(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()

	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf-test-data"), 0600); err != nil {
		t.Fatal(err)
	}
	code, handled := runCLISpecialCommand(server.URL, "admin-token", "hf-upload", []string{modelPath, "hf.co/org/model:Q4"})
	if !handled || code == 0 {
		t.Fatalf("hf-upload: handled = %v, exit code = %d; want a failure", handled, code)
	}
	if message := hfUploadUnavailableMessage; !strings.Contains(message, "hf-pull") || strings.Contains(message, "/webapp/") {
		t.Fatalf("message does not point at a working alternative: %q", message)
	}
	if requests.Load() != 0 {
		t.Fatalf("hf-upload sent %d requests", requests.Load())
	}
}

func TestHFResolveDoesNotRecommendTheRemovedUpload(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"siblings":[{"rfilename":"model.safetensors","size":1000}]}`))
	}))
	defer hub.Close()
	previousHub := hfBaseURL
	hfBaseURL = hub.URL
	t.Cleanup(func() { hfBaseURL = previousHub })
	bridge := newRouteTestBridge(t, Config{})

	rec := serveHandler(bridge.handleRouterHFResolve, http.MethodGet, "/router/hf/resolve?repo=org/onlysafetensors", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "needs_conversion") || strings.Contains(rec.Body.String(), "hf-upload") {
		t.Fatalf("resolve reply = %d %s", rec.Code, rec.Body.String())
	}
}
