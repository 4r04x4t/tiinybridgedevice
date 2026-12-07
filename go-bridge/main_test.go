package main

import (
	"encoding/json"
	"testing"
)

func TestNormalizeErrorBytes(t *testing.T) {
	raw := []byte(`{"error": "unauthorized", "reason": "missing_token", "message": "Missing token"}`)
	out := normalizeErrorBytes(401, raw)

	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Error.Type != "authentication_error" || parsed.Error.Code != "missing_token" || parsed.Error.Message != "Missing token" {
		t.Fatalf("unexpected error payload: %+v", parsed.Error)
	}
}

func TestNormalizeModelsBytes(t *testing.T) {
	raw := []byte(`[{"id":"Qwen/Qwen3-Coder-Next","supports_chat":true}]`)
	out, err := normalizeModelsBytes(raw)
	if err != nil {
		t.Fatalf("normalizeModelsBytes failed: %v", err)
	}
	var parsed struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Object != "list" || len(parsed.Data) != 1 || parsed.Data[0]["id"] != "Qwen/Qwen3-Coder-Next" {
		t.Fatalf("unexpected models payload: %+v", parsed)
	}
}

func TestResponsesToChatRequest(t *testing.T) {
	req := map[string]any{
		"model":        "Qwen/Qwen3-Coder-Next",
		"instructions": "Be concise",
		"input":        "Hello",
		"stream":       true,
	}
	chat := responsesToChatRequest(req)
	msgs, ok := chat["messages"].([]map[string]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %#v", chat["messages"])
	}
	if msgs[0]["role"] != "system" || msgs[1]["content"] != "Hello" {
		t.Fatalf("unexpected messages: %#v", msgs)
	}
}

func TestApplyTokenGuardrails(t *testing.T) {
	req := map[string]any{
		"messages": []any{
			map[string]any{"role": "system", "content": "sys"},
			map[string]any{"role": "user", "content": "old message 1 with some extra text"},
			map[string]any{"role": "assistant", "content": "old reply 1 with some extra text"},
			map[string]any{"role": "user", "content": "latest"},
		},
		"max_tokens": float64(99999),
	}
	trimmed := applyTokenGuardrails(req, 2048, 120)
	if !trimmed {
		t.Fatalf("expected trimming to occur")
	}
	if req["max_tokens"] != 2048 {
		t.Fatalf("expected max_tokens=2048, got %v", req["max_tokens"])
	}
	msgs := req["messages"].([]any)
	if len(msgs) >= 4 {
		t.Fatalf("expected oldest turns trimmed, got %d messages", len(msgs))
	}
}

func TestRewriteModelInMap(t *testing.T) {
	req := map[string]any{"model": "deepseek-chat"}
	if !rewriteModelInMap(req, "deepseek-chat=Qwen/Qwen3-Coder-Next", "") {
		t.Fatalf("expected model rewrite")
	}
	if req["model"] != "Qwen/Qwen3-Coder-Next" {
		t.Fatalf("got %v", req["model"])
	}

	req2 := map[string]any{"model": "gpt-4o"}
	if !rewriteModelInMap(req2, "*=Qwen/Qwen3-Coder-Next", "") {
		t.Fatalf("expected wildcard rewrite")
	}
	if req2["model"] != "Qwen/Qwen3-Coder-Next" {
		t.Fatalf("got %v", req2["model"])
	}
}

func TestIsModelRunning(t *testing.T) {
	raw := []byte(`{"data":[{"id":"Qwen/Qwen3-Coder-Next"}]}`)
	if !isModelRunning(raw, "Qwen/Qwen3-Coder-Next") {
		t.Fatalf("expected model to be detected as running")
	}
	if isModelRunning(raw, "other-model") {
		t.Fatalf("did not expect other-model to be detected")
	}
}
