package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// vaultQueryDevice is a device whose /kb/query answers with the given status
// and body, and which counts chat completions.
func vaultQueryDevice(status int, body string, chats *atomic.Int32) *http.Client {
	return tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/kb/query": func(req *http.Request) (*http.Response, error) {
			resp := telegramHTTPResponse(req, body)
			resp.StatusCode = status
			return resp, nil
		},
		"/v1/chat/completions": func(req *http.Request) (*http.Response, error) {
			chats.Add(1)
			return telegramHTTPResponse(req, `{"choices":[{"message":{"role":"assistant","content":"answer"}}]}`), nil
		},
	})
}

func ragTestRequest(t *testing.T) (*http.Request, map[string]any) {
	t.Helper()
	req := lanTestRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Tiiny-RAG", "vault")
	var reqMap map[string]any
	if err := json.Unmarshal([]byte(`{"model":"chat-model","messages":[{"role":"user","content":"what is in my notes?"}]}`), &reqMap); err != nil {
		t.Fatal(err)
	}
	return req, reqMap
}

func ragMessagesText(reqMap map[string]any) (int, string) {
	msgs, _ := reqMap["messages"].([]any)
	raw, _ := json.Marshal(msgs)
	return len(msgs), string(raw)
}

// A Vault error adds no context: the error text never reaches the prompt.
func TestVaultRAGAddsNoContextOnVaultError(t *testing.T) {
	var chats atomic.Int32
	bridge := newTelegramMediaBridge(t, vaultQueryDevice(http.StatusInternalServerError, `{"error":"kb down"}`, &chats))
	req, reqMap := ragTestRequest(t)

	bridge.injectVaultRAGIfRequested(req, reqMap)

	n, text := ragMessagesText(reqMap)
	if n != 1 || strings.Contains(text, "Vault KB Context") || strings.Contains(text, "kb down") {
		t.Fatalf("messages after a Vault error = %s, want only the user message", text)
	}
}

// A Vault answer is still added as context.
func TestVaultRAGAddsTheAnswerAsContext(t *testing.T) {
	var chats atomic.Int32
	bridge := newTelegramMediaBridge(t, vaultQueryDevice(http.StatusOK, `{"answer":"the notes say hello"}`, &chats))
	req, reqMap := ragTestRequest(t)

	if !bridge.injectVaultRAGIfRequested(req, reqMap) {
		t.Fatal("injectVaultRAGIfRequested reported no change")
	}

	n, text := ragMessagesText(reqMap)
	if n != 2 || !strings.Contains(text, "Vault KB Context:\\nthe notes say hello") {
		t.Fatalf("messages = %s, want the Vault answer as a system message", text)
	}
}

// The pipeline vault step fails on a Vault error, and later steps do not run.
func TestPipelineVaultStepFailsOnVaultError(t *testing.T) {
	var chats atomic.Int32
	bridge := newTelegramMediaBridge(t, vaultQueryDevice(http.StatusInternalServerError, `{"error":"kb down"}`, &chats))
	steps := []PipelineStep{{Kind: "vault", Prompt: "{{input}}"}, {Kind: "llm", Prompt: "Context:\n{{prev}}"}}

	results, err := bridge.executePipeline(context.Background(), steps, "question", "chat-model")

	if err == nil {
		t.Fatalf("results = %v, want an error from the vault step", results)
	}
	if !strings.Contains(err.Error(), "vault") || len(results) != 0 {
		t.Fatalf("err = %v, results = %v; want a vault step error and no results", err, results)
	}
	if n := chats.Load(); n != 0 {
		t.Fatalf("chat completions = %d, want 0 after the failed vault step", n)
	}
}
