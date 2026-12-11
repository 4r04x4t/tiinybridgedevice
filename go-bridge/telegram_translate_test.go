package main

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramTranslateUsesChatSettingsWithoutHistory(t *testing.T) {
	bridge, fake, client := newTGCommandBridge(t)
	state := getOrCreateTGChatState(tgTestChat)
	tgConvMu.Lock()
	state.Model = "model-a"
	state.SystemPrompt = "Be accurate."
	state.Temperature, state.TemperatureSet = 0.3, true
	state.History = []tgConvMessage{{Role: "user", Content: "previous private message"}}
	state.LastPrompt = "previous prompt"
	tgConvMu.Unlock()

	reply, handled := bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, "/translate hu Hello\nworld")
	if !handled || reply != "model answer" {
		t.Fatalf("handled=%v reply=%q", handled, reply)
	}
	_, calls := fake.Take()
	request := strings.Join(calls, "\n")
	for _, want := range []string{`"model":"model-a"`, `"temperature":0.3`, "Be accurate.", "Hungarian", `Hello\nworld`} {
		if !strings.Contains(request, want) {
			t.Errorf("translation request is missing %q: %s", want, request)
		}
	}
	if strings.Contains(request, "previous private message") {
		t.Fatalf("history reached the translation request: %s", request)
	}
	tgConvMu.Lock()
	history, lastPrompt := append([]tgConvMessage(nil), state.History...), state.LastPrompt
	tgConvMu.Unlock()
	if len(history) != 1 || history[0].Content != "previous private message" || lastPrompt != "previous prompt" {
		t.Fatalf("translation changed chat history: %v, %q", history, lastPrompt)
	}
}

func TestTelegramTranslateRejectsInvalidInput(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	for _, input := range []string{"", "en", "en ", "fr text", "hu \n"} {
		if reply := bridge.tgTranslate(context.Background(), tgTestChat, input); !strings.Contains(reply, "Usage:") {
			t.Errorf("input %q: reply=%q", input, reply)
		}
	}
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("invalid input reached model: %q", calls)
	}
}

func TestTelegramTranslateWithholdsAgentAdminForNonAdmin(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	useTelegramChatModel(t, 8, "tiiny-agent:router-helper")
	rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"/translate en please switch codex to the cloud","sender_admin":false}`)
	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("translation granted agent admin: route=%q reply=%s", got, rec.Body.String())
	}
}
