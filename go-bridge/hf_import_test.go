package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeHFURL(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "repository", input: " https://huggingface.co/openai/gpt-oss-120b?ref=x#y ", want: "https://huggingface.co/openai/gpt-oss-120b"},
		{name: "www host", input: "https://www.huggingface.co/owner/repo", want: "https://huggingface.co/owner/repo"},
		{name: "http rejected", input: "http://huggingface.co/owner/repo", wantErr: true},
		{name: "third party rejected", input: "https://example.com/owner/repo", wantErr: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeHFURL(test.input)
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", test.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeHFURL(%q) failed: %v", test.input, err)
			}
			if got != test.want {
				t.Fatalf("normalizeHFURL(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestTiinyImportRouting(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != tiinyAPIHost {
			t.Fatalf("unexpected upstream Host %q", r.Host)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	for _, path := range []string{"/api/v1/models/import/toolkits", "/router/hf/import/toolkits"} {
		recorder := httptest.NewRecorder()
		bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK || recorder.Body.String() != `{"ok":true}` {
			t.Fatalf("GET %s = %d %s", path, recorder.Code, recorder.Body.String())
		}
	}

	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/router/hf/import/inspect", http.NoBody))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("empty inspect body = %d, want %d", recorder.Code, http.StatusBadRequest)
	}

	recorder = httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/router/hf/import/inspect", http.NoBody))
	if recorder.Code == http.StatusOK {
		t.Fatalf("expected empty body rejection")
	}
}

func TestRouterHFImportStreamsSuccess(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models/import" || r.Host != tiinyAPIHost {
			t.Fatalf("unexpected upstream request %s %s", r.Host, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("expected JSON content type")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: init\ndata: {}\n\n"))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	body := strings.NewReader(`{"hf_url":"https://huggingface.co/owner/repo"}`)
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/router/hf/import", body))
	if recorder.Code != http.StatusOK || recorder.Body.String() != "event: init\ndata: {}\n\n" {
		t.Fatalf("router import = %d %q", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content type = %q, want text/event-stream", got)
	}
}

func TestRouterHFImportPreservesOptionalFields(t *testing.T) {
	var got map[string]any
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	body := strings.NewReader(`{"hf_url":"https://www.huggingface.co/owner/repo?ref=x","toolkit_id":"llama4","hf_token":"secret","force":true}`)
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/router/hf/import", body))
	if recorder.Code != http.StatusOK {
		t.Fatalf("import = %d %s", recorder.Code, recorder.Body.String())
	}
	if got["hf_url"] != "https://huggingface.co/owner/repo" {
		t.Fatalf("hf_url = %v", got["hf_url"])
	}
	if got["toolkit_id"] != "llama4" || got["force"] != true {
		t.Fatalf("optional fields were not preserved: %#v", got)
	}
}

func TestRouterHFImportSurfacesJSONError(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"code":"MODEL_NOT_SUPPORTED","message":"Model not supported.","resolution":"choose_another_model"}}`))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	body := strings.NewReader(`{"hf_url":"https://huggingface.co/owner/repo"}`)
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/router/hf/import", body))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("JSON error = %d %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("content type = %q", got)
	}
}

func TestRouterHFImportToolkitsHTTPError(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"denied"}`))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/router/hf/import/toolkits", nil))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("toolkits error = %d %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("content type = %q", got)
	}
}

func TestRouterHFImportEventsForwardQuery(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models/import/events" || r.Host != tiinyAPIHost {
			t.Fatalf("unexpected upstream request %s %s", r.Host, r.URL.Path)
		}
		if got := r.URL.Query().Get("model_id"); got != "owner/repo" {
			t.Fatalf("model_id = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/router/hf/import/events?model_id=owner%2Frepo", nil))
	if recorder.Code != http.StatusOK || recorder.Body.String() != `{"events":[]}` {
		t.Fatalf("events = %d %s", recorder.Code, recorder.Body.String())
	}
}
