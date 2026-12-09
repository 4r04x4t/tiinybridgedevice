package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMockModelIsDeterministicAndServedLocally(t *testing.T) {
	bridge := newMockModelTestBridge(t)
	body := `{"model":"tiiny-mock","messages":[{"role":"user","content":"hello"}]}`
	first := httptest.NewRecorder()
	bridge.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	second := httptest.NewRecorder()
	bridge.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if first.Code != http.StatusOK || first.Body.String() != second.Body.String() {
		t.Fatalf("mock responses differ: %d %s / %s", first.Code, first.Body.String(), second.Body.String())
	}
	if got := first.Header().Get("X-Tiiny-Served-By"); got != "local:tiiny-mock" {
		t.Fatalf("served-by = %q", got)
	}
}

func TestMockModelStructuredOutputAndProtocols(t *testing.T) {
	bridge := newMockModelTestBridge(t)
	chatBody := `{
		"model":"tiiny-mock",
		"messages":[{"role":"user","content":"answer"}],
		"response_format":{"type":"json_schema","json_schema":{"schema":{"type":"object","required":["answer"],"properties":{"answer":{"type":"integer"}}}}}
	}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("structured mock = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"content":"{\"answer\":0}"`) {
		t.Fatalf("structured mock body = %s", rec.Body.String())
	}

	requests := []struct {
		path string
		body string
		want string
	}{
		{path: "/anthropic/v1/messages", body: `{"model":"tiiny-mock","messages":[{"role":"user","content":"hi"}]}`, want: `"role":"assistant"`},
		{path: "/ollama/api/chat", body: `{"model":"tiiny-mock","messages":[{"role":"user","content":"hi"}]}`, want: `"done":true`},
		{path: "/v1/responses", body: `{"model":"tiiny-mock","input":"hi"}`, want: `"object":"response"`},
	}
	for _, request := range requests {
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, request.path, strings.NewReader(request.body)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), request.want) {
			t.Fatalf("%s = %d %s", request.path, rec.Code, rec.Body.String())
		}
	}
}

func TestMockModelStreamsOpenAIAndListsItself(t *testing.T) {
	bridge := newMockModelTestBridge(t)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"tiiny-mock","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("stream = %d %s", rec.Code, rec.Body.String())
	}
	models := httptest.NewRecorder()
	bridge.ServeHTTP(models, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(models.Body.Bytes(), &payload); err != nil || len(payload.Data) != 1 || payload.Data[0].ID != mockModelID {
		t.Fatalf("models = %s err=%v", models.Body.String(), err)
	}
}

func newMockModelTestBridge(t *testing.T) *Bridge {
	t.Helper()
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		Timeout:        time.Second,
		MockModel:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}
