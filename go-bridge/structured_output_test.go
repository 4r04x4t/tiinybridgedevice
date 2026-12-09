package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStructuredOutputSchemaValidation(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"required":             []any{"name", "score"},
		"additionalProperties": false,
		"properties": map[string]any{
			"name":  map[string]any{"type": "string", "minLength": float64(1)},
			"score": map[string]any{"type": "integer", "minimum": float64(0), "maximum": float64(10)},
		},
	}
	valid := []byte(`{"choices":[{"message":{"content":"{\"name\":\"tiiny\",\"score\":8}"}}]}`)
	if err := validateStructuredResponse(valid, schema); err != nil {
		t.Fatal(err)
	}
	invalid := []byte(`{"choices":[{"message":{"content":"{\"name\":\"tiiny\",\"score\":\"high\"}"}}]}`)
	if err := validateStructuredResponse(invalid, schema); err == nil {
		t.Fatal("invalid structured value was accepted")
	}
}

func TestPrepareStructuredOutputSetsOllamaGrammar(t *testing.T) {
	request := map[string]any{
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"schema": map[string]any{"type": "object"},
			},
		},
		"messages": []any{map[string]any{"role": "user", "content": "answer"}},
	}
	if !prepareStructuredOutput(request, "/ollama/api/chat") {
		t.Fatal("structured output was not prepared")
	}
	if _, ok := request["format"].(map[string]any); !ok {
		t.Fatalf("Ollama format missing: %#v", request)
	}
}

func TestStructuredOutputRetriesOnce(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if calls.Load() == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"not json"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"answer\":42}"}}]}`))
	}))
	defer upstream.Close()
	bridge := newStructuredOutputTestBridge(t, upstream.URL)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, structuredOutputRequest())
	if rec.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("repair status=%d calls=%d body=%s", rec.Code, calls.Load(), rec.Body.String())
	}
}

func TestStructuredOutputFailsClosedAfterRepair(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"still invalid"}}]}`))
	}))
	defer upstream.Close()
	bridge := newStructuredOutputTestBridge(t, upstream.URL)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, structuredOutputRequest())
	if rec.Code != http.StatusUnprocessableEntity || calls.Load() != 2 {
		t.Fatalf("invalid status=%d calls=%d body=%s", rec.Code, calls.Load(), rec.Body.String())
	}
}

func newStructuredOutputTestBridge(t *testing.T, upstreamURL string) *Bridge {
	t.Helper()
	bridge, err := newBridge(Config{
		OpenAIUpstream: upstreamURL + "/v1",
		AnthropicUp:    upstreamURL,
		OllamaUp:       upstreamURL,
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}

func structuredOutputRequest() *http.Request {
	body, _ := json.Marshal(map[string]any{
		"model":    "local",
		"messages": []any{map[string]any{"role": "user", "content": "answer"}},
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"schema": map[string]any{
					"type":     "object",
					"required": []any{"answer"},
					"properties": map[string]any{
						"answer": map[string]any{"type": "integer"},
					},
				},
			},
		},
	})
	return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
}
