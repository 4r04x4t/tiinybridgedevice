package main

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// When the monitor's /v1/models probe of the USB device fails but discovery
// finds the very same device again, the bridge keeps using it. That is not a
// new selection, so it must not log "auto-selected" on every monitor tick.
func TestRediscoveringTheCurrentDeviceDoesNotLogEveryTick(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "openai.api.tiiny" { // the monitor probe fails, the discovery fallback answers
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	ip := strings.TrimPrefix(srv.URL, "http://")
	previous := discoveryCandidates
	discoveryCandidates = func(string, string) []candidateIP {
		return []candidateIP{{ip: ip, transport: "usb", trusted: true}}
	}
	t.Cleanup(func() { discoveryCandidates = previous })
	b, err := newBridge(Config{
		DeviceIP: ip, OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp: "http://127.0.0.1:1", OllamaUp: "http://127.0.0.1:1", Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("newBridge: %v", err)
	}
	var logs bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	for i := 0; i < 3; i++ {
		b.refreshTransport(context.Background())
	}
	if n := strings.Count(logs.String(), "auto-selected"); n != 0 {
		t.Fatalf("re-finding the current device logged auto-selected %d times:\n%s", n, logs.String())
	}
	if !b.state.usbReachable {
		t.Fatal("the re-found device is not marked reachable")
	}
}
