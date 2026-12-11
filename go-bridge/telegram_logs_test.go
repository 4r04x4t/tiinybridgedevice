package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramClearLogsRunsOnlyAfterConfirmation(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)

	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/clear_logs",
	})
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("clear logs ran before confirmation: %q", calls)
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
	assertCalls(t, calls, []string{bridgeCall(http.MethodDelete, "/router/logs")})
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], served(http.MethodDelete, "/router/logs")) {
		t.Fatalf("clear logs result was not reported: %q", sent)
	}
}
