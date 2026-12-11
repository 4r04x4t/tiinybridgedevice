package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The device's OpenAI /v1/models lists only running models. When nothing
// runs, /v1/models must still offer the installed chat models (a request for
// one starts it) and answer an empty array, never null.
func TestModelListOffersInstalledChatModelsWhenNoneRuns(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":null}`))
		case "/api/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[
				{"id":"Qwen/Qwen3-4B-Instruct-2507","type":"Text Generation"},
				{"id":"Qwen/Qwen3.5-9B","type":"Image-Text-to-Text"},
				{"id":"baidu/ERNIE-Image-Turbo-1","type":"Text-to-Image"},
				{"id":"Qwen/Qwen3-Embedding-8b","type":"Text Embedding"}]}`))
		default:
			http.NotFound(w, r)
		}

	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: device.URL + "/v1", DeviceIP: strings.TrimPrefix(device.URL, "http://")})
	rec := httptest.NewRecorder()
	bridge.handleUnifiedModels(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Data == nil {
		t.Fatalf("data is not an array: %s", rec.Body.String())
	}
	ids := map[string]bool{}
	for _, m := range out.Data {
		ids[m["id"].(string)] = true
	}
	if !ids["Qwen/Qwen3-4B-Instruct-2507"] || !ids["Qwen/Qwen3.5-9B"] {
		t.Fatalf("installed chat models missing: %s", rec.Body.String())
	}
	if ids["baidu/ERNIE-Image-Turbo-1"] || ids["Qwen/Qwen3-Embedding-8b"] {
		t.Fatalf("non-chat models listed: %s", rec.Body.String())
	}
}

func TestTelegramOffersInstalledModelsWhenNoneRuns(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
		case "/api/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"test-chat","type":"Text Generation"},{"id":"test-image","type":"Text-to-Image"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: device.URL + "/v1", DeviceIP: strings.TrimPrefix(device.URL, "http://")})

	list := bridge.tgFetchModels(context.Background())
	if !strings.Contains(list, "test-chat") || strings.Contains(list, "test-image") {
		t.Fatalf("Telegram model list = %q", list)
	}
	if got := bridge.tgPickModel(context.Background()); got != "test-chat" {
		t.Fatalf("Telegram default model = %q, want test-chat", got)
	}
}
