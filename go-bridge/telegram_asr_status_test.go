package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// asrReplyDevice is a device whose /v1/audio/transcriptions answers with the
// given status and body, and which counts Vault uploads.
func asrReplyDevice(status int, body string, uploads *atomic.Int32) *http.Client {
	return tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/audio/transcriptions": func(req *http.Request) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, req.Body)
			resp := telegramHTTPResponse(req, body)
			resp.StatusCode = status
			return resp, nil
		},
		"/kb/upload": func(req *http.Request) (*http.Response, error) {
			uploads.Add(1)
			_, _ = io.Copy(io.Discard, req.Body)
			return telegramHTTPResponse(req, `{"ok":true}`), nil
		},
	})
}

// A device error reply or a reply without a transcript is an error, never
// the transcript itself.
func TestTelegramTranscriptionRefusesDeviceErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"model loading", http.StatusServiceUnavailable, `{"error":{"message":"model loading","type":"server_error","code":"loading"}}`},
		{"server error with text field", http.StatusInternalServerError, `{"text":"partial"}`},
		{"ok without text", http.StatusOK, `{"error":{"message":"bad audio"}}`},
		{"ok with empty text", http.StatusOK, `{"text":"  "}`},
		{"ok not json", http.StatusOK, `<html>gateway</html>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var uploads atomic.Int32
			bridge := newTelegramMediaBridge(t, asrReplyDevice(tc.status, tc.body, &uploads))
			telegram := &tgMediaFake{fileBytes: 64}

			text, err := bridge.tgTranscribeAudio(context.Background(), telegram.client(), "voice-id", "voice.ogg")

			if err == nil || text != "" {
				t.Fatalf("transcript = %q, err = %v; want an error and no transcript", text, err)
			}
		})
	}
}

// The error names the HTTP status and is translated.
func TestTelegramTranscriptionErrorIsTranslated(t *testing.T) {
	var uploads atomic.Int32
	bridge := newTelegramMediaBridge(t, asrReplyDevice(http.StatusServiceUnavailable, `{"error":{"message":"model loading"}}`, &uploads))
	telegram := &tgMediaFake{fileBytes: 64}
	ctx := withLang(context.Background(), "hu")

	_, err := bridge.tgTranscribeAudio(ctx, telegram.client(), "voice-id", "voice.ogg")

	if err == nil {
		t.Fatal("want an error for a 503 reply")
	}
	detail := `{"error":{"message":"model loading"}}`
	want := tr("hu", "telegram.asr_error", "code", "503", "detail", detail)
	if err.Error() != want || want == tr("en", "telegram.asr_error", "code", "503", "detail", detail) || !strings.Contains(want, "503") {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

// A forwarded voice note whose transcription failed is not saved to the
// Vault, and the user is told it failed.
func TestTelegramForwardedVoiceWithASRErrorIsNotSavedToVault(t *testing.T) {
	var uploads atomic.Int32
	bridge := newTelegramMediaBridge(t, asrReplyDevice(http.StatusServiceUnavailable, `{"error":{"message":"model loading"}}`, &uploads))
	telegram := &tgMediaFake{fileBytes: 64}
	item := tgForwardItem{ChatID: 7, Kind: "voice", FileID: "voice-id"}

	reply, err := bridge.processTGForwardAction(context.Background(), telegram.client(), item, "vault")

	if err == nil {
		t.Fatalf("reply = %q, want an error", reply)
	}
	if n := uploads.Load(); n != 0 {
		t.Fatalf("Vault uploads = %d, want 0", n)
	}
}
