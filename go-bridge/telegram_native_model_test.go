package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramNativeModelDeleteRequiresConfirmation(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)
	var paths []string
	inner := bridge.httpClient.Transport
	bridge.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.telegram.org" {
			paths = append(paths, req.URL.EscapedPath())
		}
		return inner.RoundTrip(req)
	})
	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/model_delete owner/model",
	})
	if len(paths) != 0 {
		t.Fatalf("delete ran before confirmation: %q", paths)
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
	if len(paths) != 1 || paths[0] != "/api/v1/models/owner%2Fmodel" {
		t.Fatalf("delete paths = %q, want encoded model ID", paths)
	}
	sent, calls := fake.Take()
	assertCalls(t, calls, []string{deviceCall("DELETE", tgTestDevice, "/api/v1/models/owner%2Fmodel")})
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "HTTP 200") {
		t.Fatalf("delete result was not reported: %q", sent)
	}
}

func TestTelegramNativeModelDeleteRejectsInvalidIDs(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	for _, id := range []string{"", ".", "..", "../model", "owner/..", "owner//model", "owner/model?x", strings.Repeat("x", 257)} {
		if reply := bridge.tgDeleteNativeModel(context.Background(), id); !strings.Contains(reply, "Usage:") {
			t.Errorf("id %q: reply=%q", id, reply)
		}
	}
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("invalid IDs reached device: %q", calls)
	}
}

func TestTelegramNativeModelDeleteReportsDeviceFailure(t *testing.T) {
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
				"/api/v1/models/source-1": tt.call,
			}))
			if got := bridge.tgDeleteNativeModel(context.Background(), "source-1"); !strings.Contains(got, tt.want) {
				t.Fatalf("reply = %q, want %q", got, tt.want)
			}
		})
	}
}
