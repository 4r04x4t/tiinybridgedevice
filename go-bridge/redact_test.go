package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	fakeBotToken    = "123456789:AAfake-bot-token_for-tests"
	fakeDynDNSToken = "fake-dyndns-token-for-tests"
)

func TestScrubSecretsRemovesURLTokens(t *testing.T) {
	cases := []struct {
		name string
		in   string
		gone string
		keep string
	}{
		{
			name: "telegram url error",
			in:   (&url.Error{Op: "Get", URL: "https://api.telegram.org/bot" + fakeBotToken + "/getFile?file_id=abc", Err: errors.New("timeout")}).Error(),
			gone: fakeBotToken, keep: "api.telegram.org/bot[redacted]/getFile",
		},
		{
			name: "telegram file download",
			in:   "Get \"https://api.telegram.org/file/bot" + fakeBotToken + "/voice/file_1.oga\": EOF",
			gone: fakeBotToken, keep: "/voice/file_1.oga",
		},
		{
			name: "telegram token on another base url",
			in:   "Post \"http://127.0.0.1:9/bot" + fakeBotToken + "/sendMessage\": refused",
			gone: "AAfake-bot-token_for-tests", keep: "/sendMessage",
		},
		{
			name: "dyndns query token",
			in:   (&url.Error{Op: "Get", URL: "https://www.duckdns.org/update?domains=home&token=" + fakeDynDNSToken + "&ip=", Err: errors.New("no such host")}).Error(),
			gone: fakeDynDNSToken, keep: "domains=home&token=[redacted]&ip=",
		},
		{
			name: "ordinary text is untouched",
			in:   "max_tokens=128 prompt_tokens=5 served 3 requests",
			keep: "max_tokens=128 prompt_tokens=5 served 3 requests",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scrubSecrets(tc.in)
			if tc.gone != "" && strings.Contains(got, tc.gone) {
				t.Fatalf("secret still present: %s", got)
			}
			if !strings.Contains(got, tc.keep) {
				t.Fatalf("expected %q in %q", tc.keep, got)
			}
		})
	}
}

func TestLogBufferNeverStoresURLTokens(t *testing.T) {
	buf := &ringLogBuffer{max: 50, maxBytes: 64 * 1024, subscribers: map[chan LogRecord]struct{}{}}
	logger := log.New(scrubbingWriter{dst: buf}, "", 0)
	logger.Printf("[dyndns] duckdns update failed: %v", &url.Error{
		Op: "Get", URL: "https://www.duckdns.org/update?domains=home&token=" + fakeDynDNSToken + "&ip=", Err: errors.New("dial tcp: i/o timeout"),
	})
	_, _ = buf.Write([]byte("telegram poll error: Get \"https://api.telegram.org/bot" + fakeBotToken + "/getUpdates\": EOF\n"))

	stored := strings.Join(buf.Snapshot(), "\n")
	if strings.Contains(stored, fakeDynDNSToken) || strings.Contains(stored, fakeBotToken) {
		t.Fatalf("log buffer kept a secret: %s", stored)
	}
	if !strings.Contains(stored, "update failed") || !strings.Contains(stored, "getUpdates") {
		t.Fatalf("log lines lost their content: %s", stored)
	}
}

func TestDynDNSFailureDoesNotExposeTokenOnHealth(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DynDNSProvider: "duckdns", DynDNSDomain: "home", DynDNSToken: fakeDynDNSToken})
	bridge.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: lookup www.duckdns.org: no such host")
	})}
	previous := getDynDNSStatus()
	t.Cleanup(func() {
		dynDNSState.mu.Lock()
		dynDNSState.status = previous
		dynDNSState.mu.Unlock()
	})

	bridge.updateDynDNSOnce(context.Background())

	status := getDynDNSStatus()
	if status.LastError == "" || strings.Contains(status.LastError, fakeDynDNSToken) {
		t.Fatalf("dyndns last error = %q", status.LastError)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if strings.Contains(rec.Body.String(), fakeDynDNSToken) {
		t.Fatalf("/health exposed the DynDNS token")
	}
}

func TestTelegramSendNeverContainsOwnSecrets(t *testing.T) {
	var sent []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(raw, &payload)
		sent = append(sent, payload.Text)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte(`{"ok":true}`))), Header: http.Header{}}, nil
	})}
	bridge := newRouteTestBridge(t, Config{TGToken: fakeBotToken, BridgeToken: "admin-token-for-tests"})
	failure := &url.Error{Op: "Get", URL: "https://api.telegram.org/bot" + fakeBotToken + "/getFile?file_id=1", Err: errors.New("timeout")}

	bridge.tgSendMessage(context.Background(), client, 7, "audio download error: "+failure.Error()+" (admin admin-token-for-tests) key=value stays")

	if len(sent) != 1 {
		t.Fatalf("messages sent = %d", len(sent))
	}
	if strings.Contains(sent[0], fakeBotToken) || strings.Contains(sent[0], "admin-token-for-tests") {
		t.Fatalf("message contains a secret: %s", sent[0])
	}
	if !strings.Contains(sent[0], "audio download error") || !strings.Contains(sent[0], "key=value stays") {
		t.Fatalf("message lost ordinary text: %s", sent[0])
	}
}
