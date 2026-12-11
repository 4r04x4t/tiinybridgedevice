package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramVaultDeleteRequiresConfirmation(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)
	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/vault_delete source-123",
	})
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("delete ran before confirmation: %q", calls)
	}
	var token string
	tgConfirmMu.Lock()
	for id := range tgConfirmStore {
		token = id
	}
	tgConfirmMu.Unlock()
	if token == "" {
		t.Fatal("no confirmation was requested")
	}
	bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: tgTestChat}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: tgTestChat}}, Data: "cfm:" + token,
	})
	sent, calls := fake.Take()
	assertCalls(t, calls, []string{deviceCall("DELETE", "kb.tiiny.local", "/kb/sources/source-123")})
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "HTTP 200") {
		t.Fatalf("delete result was not reported: %q", sent)
	}
}

func TestTelegramVaultDeleteRejectsUnsafeSourceIDs(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	for _, id := range []string{"", ".", "..", "../other", "x/y", "x?y", strings.Repeat("x", 129)} {
		if reply := bridge.tgVaultDelete(context.Background(), id); !strings.Contains(reply, "Usage:") {
			t.Errorf("id %q: reply = %q", id, reply)
		}
	}

	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("unsafe IDs reached device: %q", calls)
	}
}

func TestTelegramVaultDeleteReportsDeviceFailure(t *testing.T) {
	tests := []struct {
		name string
		call func(*http.Request) (*http.Response, error)
		want string
	}{
		{"status", func(req *http.Request) (*http.Response, error) {
			resp := telegramHTTPResponse(req, "")
			resp.StatusCode = http.StatusForbidden
			return resp, nil
		}, "HTTP 403"},
		{"connection", func(*http.Request) (*http.Response, error) {
			return nil, errors.New("device unavailable")
		}, "device unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bridge := newTelegramMediaBridge(t, tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
				"/kb/sources/source-1": tt.call,
			}))
			if got := bridge.tgVaultDelete(context.Background(), "source-1"); !strings.Contains(got, tt.want) {
				t.Fatalf("reply = %q, want %q", got, tt.want)
			}
		})
	}
}
