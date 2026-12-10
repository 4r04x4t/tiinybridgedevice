package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func localSessionTurns(groups, toolBytes int) []map[string]any {
	messages := []map[string]any{
		{"role": "system", "content": localSessionSystemPrompt()},
		{"role": "user", "content": "the task"},
	}
	for i := 0; i < groups; i++ {
		id := fmt.Sprintf("call_%d", i)
		messages = append(messages,
			map[string]any{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"id": id}}},
			map[string]any{"role": "tool", "tool_call_id": id, "content": strings.Repeat("x", toolBytes)},
			map[string]any{"role": "tool", "tool_call_id": id + "b", "content": "second result"},
		)
	}
	return messages
}

func assertLocalSessionIsCoherent(t *testing.T, trimmed []map[string]any, lastCallID string) {
	t.Helper()
	if len(trimmed) < 3 || trimmed[0]["role"] != "system" || trimmed[1]["content"] != "the task" {
		t.Fatalf("trimming removed the system message or the user's task: %v", trimmed[:min(len(trimmed), 2)])
	}
	for i, message := range trimmed {
		if message["role"] != "tool" {
			continue
		}
		previous := trimmed[i-1]["role"]
		if previous != "assistant" && previous != "tool" {
			t.Fatalf("message %d is a tool result without its assistant tool call", i)
		}
	}
	if last := trimmed[len(trimmed)-1]; last["tool_call_id"] != lastCallID+"b" {
		t.Fatalf("the newest tool results were dropped: %v", last)
	}
}

func TestLocalSessionTrimKeepsTheTaskAndWholeToolGroups(t *testing.T) {
	trimmed := trimLocalSessionMessages(localSessionTurns(30, 16))
	if len(trimmed) > maxLocalSessionMessages {
		t.Fatalf("kept %d messages, limit %d", len(trimmed), maxLocalSessionMessages)
	}
	assertLocalSessionIsCoherent(t, trimmed, "call_29")

	trimmed = trimLocalSessionMessages(localSessionTurns(10, 30*1024))
	if raw, _ := json.Marshal(trimmed); len(raw) > maxLocalSessionBytes {
		t.Fatalf("kept %d bytes, limit %d", len(raw), maxLocalSessionBytes)
	}
	assertLocalSessionIsCoherent(t, trimmed, "call_9")
}

func TestLocalSessionTrimDoesNotRescanTheListForEveryDrop(t *testing.T) {
	messages := localSessionTurns(4000, 16)
	started := time.Now()
	trimmed := trimLocalSessionMessages(messages)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("trimming %d messages took %s", len(messages), elapsed)
	}
	assertLocalSessionIsCoherent(t, trimmed, "call_3999")
}

func TestLocalSessionRejectsAnOversizedPrompt(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	body := `{"model":"m","prompt":"` + strings.Repeat("x", maxLocalSessionPromptBytes+1) + `"}`
	rec := authTestRequest(bridge, http.MethodPost, "/router/local-session/big-prompt", body, "admin-token", "192.168.1.93:40000")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "prompt_too_large") {
		t.Fatalf("an oversized prompt answered %d %.200s", rec.Code, rec.Body.String())
	}
	if model.requestBodies() != "" {
		t.Fatal("the oversized prompt reached the model")
	}
}
