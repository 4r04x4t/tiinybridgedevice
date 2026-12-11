package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramHFStateCommands(t *testing.T) {
	cases := []struct {
		command string
		call    string
	}{
		{"/hf_ps", "bridge GET /router/hf/ollama/ps"},
		{"/hf_mem", "bridge GET /router/hf/memory"},
		{"/hf_load hf.co/org/model:Q4", `bridge POST /router/hf/ollama/load {"model":"hf.co/org/model:Q4"}`},
		{"/hf_load hf.co/org/model:Q4 1h", `bridge POST /router/hf/ollama/load {"keep_alive":"1h","model":"hf.co/org/model:Q4"}`},
		{"/hf_unload hf.co/org/model:Q4", `bridge POST /router/hf/ollama/unload {"model":"hf.co/org/model:Q4"}`},
		{"/hf_unload_all", `bridge POST /router/hf/ollama/unload {"all":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			bridge, fake, _ := newTGCommandBridge(t)
			reply, handled := bridge.handleTGAdminCommand(context.Background(), tc.command)
			_, calls := fake.Take()
			if !handled || !strings.Contains(reply, `"served"`) {
				t.Fatalf("command handled=%v reply=%q", handled, reply)
			}
			assertCalls(t, calls, []string{tc.call})
		})
	}
}

func TestTelegramHFLoadRejectsExtraArguments(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	reply, handled := bridge.handleTGAdminCommand(context.Background(), "/hf_load hf.co/org/model 1h extra")
	_, calls := fake.Take()
	if !handled || !strings.Contains(reply, "Usage:") || len(calls) != 0 {
		t.Fatalf("handled=%v reply=%q calls=%q", handled, reply, calls)
	}
}

func TestTelegramHFUnloadNeedsConfirmation(t *testing.T) {
	for _, command := range []string{"/hf_unload hf.co/org/model", "/hf_unload_all"} {
		t.Run(command, func(t *testing.T) {
			clearTelegramConfirms(t)
			bridge, fake, client := newTGCommandBridge(t)
			var calls int
			previous := tgServeLocalOverride
			tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/router/hf/ollama/unload" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				rec := httptest.NewRecorder()
				if _, ok := decodeOllamaLoadRequest(rec, r, true); !ok {
					t.Errorf("unload request rejected: %s", rec.Body.String())
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			}
			t.Cleanup(func() { tgServeLocalOverride = previous })
			bridge.handleTGMessage(context.Background(), client, &tgMessage{
				MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: command,
			})
			if calls != 0 {
				t.Fatal("unload ran before confirmation")
			}
			var token string
			tgConfirmMu.Lock()
			for id := range tgConfirmStore {
				token = id
			}
			tgConfirmMu.Unlock()
			if token == "" {
				t.Fatal("no confirmation requested")
			}
			bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
				ID: "cb", From: &tgUser{ID: tgTestChat}, Message: &tgMessage{Chat: tgChat{ID: tgTestChat}}, Data: "cfm:" + token,
			})
			sent, _ := fake.Take()
			if calls != 1 || !strings.Contains(sent[len(sent)-1], `"ok":true`) {
				t.Fatalf("unload calls=%d, replies=%q", calls, sent)
			}
		})
	}
}

func TestTelegramHFLoadHasModelLoadingDeadline(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGAllowedUsers: "7", Timeout: time.Minute, HFTimeout: 15 * time.Minute})
	job, ok := bridge.tgUpdateJob(tgTextUpdate(7, "/hf_load@mybot hf.co/org/model"))
	if !ok {
		t.Fatal("load update was refused")
	}
	if got := bridge.tgHandlerTimeout(job); got < 15*time.Minute+tgReplyBudget {
		t.Fatalf("load deadline %s cannot cover HF loading", got)
	}
	bridge.cfg.HFTimeout = time.Duration(1<<63 - 1)
	if got := bridge.tgHandlerTimeout(job); got != time.Duration(1<<63-1) {
		t.Fatalf("overflowing load deadline = %s", got)
	}
}
