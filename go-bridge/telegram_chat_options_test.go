package main

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramChatOptionsReachTheModel(t *testing.T) {
	bridge, fake, client := newTGCommandBridge(t)
	ctx := context.Background()
	state := getOrCreateTGChatState(tgTestChat)
	tgConvMu.Lock()
	state.Model = "model-a"
	tgConvMu.Unlock()
	for _, command := range []string{"/temperature 0", "/thinking off"} {
		if reply, handled := bridge.handleTGExtendedCommand(ctx, client, tgTestChat, command); !handled || strings.Contains(reply, "Usage:") {
			t.Fatalf("%s: handled=%v reply=%q", command, handled, reply)
		}
	}
	_ = bridge.tgChatWithMemory(ctx, tgTestChat, "hello")
	_, calls := fake.Take()
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, `"temperature":0`) || !strings.Contains(joined, `"enable_thinking":false`) {
		t.Fatalf("chat requests lack chosen options: %s", joined)
	}
	for _, command := range []string{"/temperature default", "/thinking default"} {
		_, _ = bridge.handleTGExtendedCommand(ctx, client, tgTestChat, command)
	}
	_ = bridge.tgChatWithMemory(ctx, tgTestChat, "hello again")
	_, calls = fake.Take()
	joined = strings.Join(calls, "\n")
	if strings.Contains(joined, `"temperature"`) || strings.Contains(joined, `"enable_thinking"`) {
		t.Fatalf("default options unexpectedly changed the request: %s", joined)
	}
}

func TestTelegramChatOptionsRejectInvalidValues(t *testing.T) {
	bridge, _, client := newTGCommandBridge(t)
	for _, command := range []string{"/temperature 2", "/thinking on"} {
		_, _ = bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, command)
	}
	for _, command := range []string{"/temperature NaN", "/temperature +Inf", "/temperature -1", "/temperature 2.1", "/thinking maybe"} {
		reply, handled := bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, command)
		if !handled || !strings.Contains(reply, "Usage:") {
			t.Errorf("%s: handled=%v reply=%q", command, handled, reply)
		}
	}
	state := getOrCreateTGChatState(tgTestChat)
	tgConvMu.Lock()
	temperature, thinking := state.Temperature, state.Thinking
	tgConvMu.Unlock()
	if temperature != 2 || !thinking {
		t.Fatalf("invalid input changed the options: temperature=%g thinking=%v", temperature, thinking)
	}
}

func TestTelegramChatOptionsArePerChat(t *testing.T) {
	bridge, _, client := newTGCommandBridge(t)
	const otherChat = tgTestChat + 1
	forgetTelegramChats(t, otherChat)
	_, _ = bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, "/thinking on")
	first := getOrCreateTGChatState(tgTestChat)
	second := getOrCreateTGChatState(otherChat)
	tgConvMu.Lock()
	firstSet, firstValue := first.ThinkingSet, first.Thinking
	secondSet := second.ThinkingSet
	tgConvMu.Unlock()
	if !firstSet || !firstValue || secondSet {
		t.Fatalf("thinking preferences leaked: first=(%v,%v) second=%v", firstSet, firstValue, secondSet)
	}
}
