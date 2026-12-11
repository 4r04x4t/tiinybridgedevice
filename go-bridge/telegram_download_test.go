package main

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramNativeDownloadRequiresConfirmation(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)
	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/download owner/model",
	})
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("download ran before confirmation: %q", calls)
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
	assertCalls(t, calls, []string{deviceCall("POST", tgTestDevice, "/api/v1/models/owner/model/download {}")})
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "HTTP 200") {
		t.Fatalf("download result was not reported: %q", sent)
	}
}

func TestTelegramNativeDownloadRejectsInvalidIDs(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	for _, id := range []string{"single", "../model", "owner/..", "owner/model/extra", "owner/model?x", "owner/" + strings.Repeat("x", 256)} {
		reply, handled := bridge.handleTGAdminCommand(context.Background(), "/download "+id)
		if !handled || !strings.Contains(reply, "Usage:") {
			t.Errorf("id %q: handled=%v reply=%q", id, handled, reply)
		}
	}
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("invalid IDs reached device: %q", calls)
	}
}
