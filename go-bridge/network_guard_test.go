package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// useTestTelegramAPI points every Telegram Bot API call at a local fake for
// the duration of the test.
func useTestTelegramAPI(t *testing.T, baseURL string) {
	t.Helper()
	previous := telegramAPIBase
	telegramAPIBase = baseURL
	t.Cleanup(func() { telegramAPIBase = previous })
}

// useTestWebSearch points the web_search tool at a local fake. The production
// client refuses private addresses, so the test uses a plain client.
func useTestWebSearch(t *testing.T, endpoint string) {
	t.Helper()
	previousEndpoint, previousClient := webSearchEndpoint, newWebSearchHTTPClient
	webSearchEndpoint = endpoint
	newWebSearchHTTPClient = func() *http.Client { return &http.Client{Timeout: 5 * time.Second} }
	t.Cleanup(func() { webSearchEndpoint, newWebSearchHTTPClient = previousEndpoint, previousClient })
}

func TestLoopbackTarget(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8080":         true,
		"127.8.9.10:1":           true,
		"[::1]:443":              true,
		"localhost:11435":        true,
		"::1":                    true,
		"192.168.1.1:80":         false,
		"10.0.0.2:39218":         false,
		"192.0.2.1:1234":         false,
		"0.0.0.0:80":             false,
		"[2001:db8::1]:443":      false,
		"api.telegram.org:443":   false,
		"localhost.example:80":   false,
		"[127.0.0.1:1234]:39218": false,
		"":                       false,
	}
	for address, want := range cases {
		if got := loopbackTarget(address); got != want {
			t.Errorf("loopbackTarget(%q) = %v, want %v", address, got, want)
		}
	}
}

// TestNetworkGuardRefusesNonLoopbackTargets proves that the guard installed
// by TestMain covers every way the package opens connections. It swaps in a
// private guard so that its own deliberate attempts do not fail the run.
func TestNetworkGuardRefusesNonLoopbackTargets(t *testing.T) {
	guard := &networkGuard{blocked: map[string]int{}}
	installNetworkGuard(guard)
	t.Cleanup(func() { installNetworkGuard(testNetworkGuard) })

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("local"))
	}))
	defer local.Close()

	attempts := []struct {
		name    string
		blocked string
		run     func() error
	}{
		{"default transport, public address", "dial 192.0.2.1:80", func() error {
			_, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://192.0.2.1/")
			return err
		}},
		{"default transport, host name", "dial example.invalid:80", func() error {
			_, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://example.invalid/")
			return err
		}},
		{"SSRF-checked client, host name", "lookup example.invalid", func() error {
			_, err := newSafePublicHTTPClient(2*time.Second, true).Get("http://example.invalid/")
			return err
		}},
		{"SSRF-checked client, LAN address", "dial 192.168.77.1:80", func() error {
			_, err := newSafePublicHTTPClient(2*time.Second, true).Get("http://192.168.77.1/")
			return err
		}},
		{"default resolver", "dns query via", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := net.DefaultResolver.LookupHost(ctx, "example.invalid")
			return err
		}},
	}
	for _, attempt := range attempts {
		before := len(guard.Blocked())
		if err := attempt.run(); err == nil {
			t.Errorf("%s: the request went through", attempt.name)
		}
		blocked := strings.Join(guard.Blocked(), "\n")
		if len(guard.Blocked()) == before || !strings.Contains(blocked, attempt.blocked) {
			t.Errorf("%s: guard did not record %q; recorded:\n%s", attempt.name, attempt.blocked, blocked)
		}
	}

	bridge, err := newBridge(Config{OpenAIUpstream: "http://192.0.2.10/v1", AnthropicUp: "http://192.0.2.10", OllamaUp: "http://192.0.2.10", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("newBridge: %v", err)
	}
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if !strings.Contains(strings.Join(guard.Blocked(), "\n"), "dial 192.0.2.10:80") {
		t.Errorf("bridge transport was not guarded: status %d, recorded %v", recorder.Code, guard.Blocked())
	}

	response, err := (&http.Client{Timeout: 2 * time.Second}).Get(local.URL)
	if err != nil {
		t.Fatalf("loopback request was refused: %v", err)
	}
	_ = response.Body.Close()
	if len(testNetworkGuard.Blocked()) != 0 {
		t.Errorf("the package guard already recorded blocked targets: %v", testNetworkGuard.Blocked())
	}
}
