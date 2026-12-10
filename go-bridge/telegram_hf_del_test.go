package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The confirmed /hf_del must send the body that the delete route reads. The
// route's own decoder judges the request here, so the two cannot drift apart.
func TestTelegramConfirmedHFDeleteNamesTheModelForTheRoute(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)
	var decoded []string
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
		refusal := httptest.NewRecorder()
		payload, ok := decodeOllamaModelRequest(refusal, r)
		if !ok {
			t.Errorf("the delete route refuses the bot's request: %s", refusal.Body.String())
		}
		decoded = append(decoded, r.Method+" "+r.URL.Path+" "+payload.Model)
		_, _ = w.Write([]byte(`{"status":"deleted"}`))
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })

	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/hf_del hf.co/org/model:tag",
	})
	if len(decoded) != 0 {
		t.Fatalf("/hf_del ran before it was confirmed: %q", decoded)
	}
	var token string
	tgConfirmMu.Lock()
	for id := range tgConfirmStore {
		token = id
	}
	tgConfirmMu.Unlock()
	bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: tgTestChat}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: tgTestChat}}, Data: "cfm:" + token,
	})

	if len(decoded) != 1 || decoded[0] != "DELETE /router/hf/ollama/delete hf.co/org/model:tag" {
		t.Fatalf("delete requests = %q, want one for the model", decoded)
	}
	sent, _ := fake.Take()
	if last := sent[len(sent)-1]; !strings.Contains(last, "deleted") {
		t.Fatalf("the result was not reported: %q", sent)
	}
}
