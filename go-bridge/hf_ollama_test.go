package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNormalizeOllamaHFModel(t *testing.T) {
	cases := []struct {
		name    string
		payload ollamaModelRequest
		want    string
		wantErr bool
	}{
		{name: "hf url", payload: ollamaModelRequest{HFURL: "https://www.huggingface.co/owner/repo?ref=x"}, want: "hf.co/owner/repo"},
		{name: "huggingface host", payload: ollamaModelRequest{Model: "huggingface.co/owner/repo"}, want: "hf.co/owner/repo"},
		{name: "quantization", payload: ollamaModelRequest{Model: "hf.co/owner/repo", Quant: "Q4_K_M"}, want: "hf.co/owner/repo:Q4_K_M"},
		{name: "explicit quantization wins", payload: ollamaModelRequest{Model: "hf.co/owner/repo:Q8_0", Quant: "Q4_K_M"}, want: "hf.co/owner/repo:Q8_0"},
		{name: "plain ollama model", payload: ollamaModelRequest{Model: "llama3.2:1b"}, want: "llama3.2:1b"},
		{name: "invalid", payload: ollamaModelRequest{}, wantErr: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeOllamaHFModel(test.payload)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeOllamaHFModel failed: %v", err)
			}
			if got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestOpenWebUIBaseURL(t *testing.T) {
	device, _ := url.Parse("http://172.27.3.45")
	if got := (&Bridge{}).openWebUIBase(device).Host; got != "172.27.3.45:9891" {
		t.Fatalf("default host = %q, want %q", got, "172.27.3.45:9891")
	}
	device, _ = url.Parse("http://127.0.0.1:8443")
	if got := (&Bridge{}).openWebUIBase(device).Host; got != "127.0.0.1:8443" {
		t.Fatalf("test host = %q, want %q", got, "127.0.0.1:8443")
	}
}

func TestRouterHFOllamaFallback(t *testing.T) {
	// The pull is checked against HuggingFace first and no longer starts when
	// that check cannot run. Keep that lookup on a local fake hub, so the test
	// never contacts the real one, and record what was asked.
	var hubPaths []string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hubPaths = append(hubPaths, r.URL.Path)
		_, _ = w.Write([]byte(`{"siblings":[{"rfilename":"repo-Q4_K_M.gguf","size":1000}]}`))
	}))
	defer hub.Close()
	previousHub := hfBaseURL
	hfBaseURL = hub.URL
	t.Cleanup(func() { hfBaseURL = previousHub })

	var pullBody map[string]any
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auths/signin":
			var credentials map[string]string
			_ = json.NewDecoder(r.Body).Decode(&credentials)
			if credentials["email"] != "owui-test@example.invalid" || credentials["password"] != "rotated-test-pass" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"test-token"}`))
		case r.URL.Path == "/api/v1/auths/admin/config":
			// The lockdown reads the config, then saves it whole.
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/ollama/api/tags":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"hf.co/owner/repo:Q4_K_M"}]}`))
		case r.URL.Path == "/ollama/api/pull" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&pullBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		case r.URL.Path == "/ollama/api/chat" && r.Method == http.MethodPost:
			var chatBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&chatBody)
			if chatBody["model"] != "hf.co/owner/repo:Q4_K_M" {
				t.Fatalf("unexpected chat body: %#v", chatBody)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"message":{"content":"ok"}}`))
		default:
			t.Fatalf("unexpected upstream request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer device.Close()

	bridge, err := newBridge(Config{DeviceIP: strings.TrimPrefix(device.URL, "http://"), OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "rotated-test-pass", OpenAIUpstream: "http://openai.api.tiiny/v1", AnthropicUp: "http://anthropic.api.tiiny", OllamaUp: "http://ollama.api.tiiny"})
	if err != nil {
		t.Fatalf("newBridge failed: %v", err)
	}
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, lanTestRequest(http.MethodGet, "/router/hf/ollama/models", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "hf.co/owner/repo:Q4_K_M") {
		t.Fatalf("models = %d %s", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	bridge.ServeHTTP(recorder, lanTestRequest(http.MethodPost, "/router/hf/ollama/pull", strings.NewReader(`{"hf_url":"https://huggingface.co/owner/repo","quantization":"Q4_K_M"}`)))
	if recorder.Code != http.StatusOK || recorder.Body.String() != `{"status":"success"}` {
		t.Fatalf("pull = %d %s", recorder.Code, recorder.Body.String())
	}
	if pullBody["model"] != "hf.co/owner/repo:Q4_K_M" || pullBody["stream"] != true {
		t.Fatalf("unexpected pull body: %#v", pullBody)
	}

	recorder = httptest.NewRecorder()
	bridge.ServeHTTP(recorder, lanTestRequest(http.MethodPost, "/router/hf/ollama/chat", strings.NewReader(`{"model":"https://huggingface.co/owner/repo","quantization":"Q4_K_M","messages":[{"role":"user","content":"hi"}]}`)))
	if recorder.Code != http.StatusOK || recorder.Body.String() != `{"message":{"content":"ok"}}` {
		t.Fatalf("chat = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestRouterHFOllamaPullURLMemoryPreflight(t *testing.T) {
	oversize := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "2147483648")
		w.WriteHeader(http.StatusOK)
	}))
	defer oversize.Close()
	bridge, err := newBridge(Config{
		OpenAIUpstream:   "http://127.0.0.1:1/v1",
		AnthropicUp:      "http://127.0.0.1:1",
		OllamaUp:         "http://127.0.0.1:1",
		AllowPrivateURLs: true,
		OllamaMaxModelGB: 1,
		Timeout:          time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"url": oversize.URL + "/large.gguf", "model": "large"})
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, lanTestRequest(http.MethodPost, "/router/hf/ollama/pull-url", bytes.NewReader(body)))
	// pull-url never downloaded anything; it no longer probes the URL either
	// and answers 501 instead of judging a size it would not use.
	if recorder.Code != http.StatusNotImplemented || !strings.Contains(recorder.Body.String(), "not_implemented") {
		t.Fatalf("pull-url = %d %s", recorder.Code, recorder.Body.String())
	}
}
