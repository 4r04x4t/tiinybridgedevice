package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestPastedHuggingFaceURLsBecomeHFModelNames(t *testing.T) {
	cases := []struct {
		payload ollamaModelRequest
		want    string
	}{
		{ollamaModelRequest{Model: "https://huggingface.co/bartowski/Llama-3.2-1B-Instruct-GGUF"}, "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF"},
		{ollamaModelRequest{Model: "https://huggingface.co/bartowski/Llama-3.2-1B-Instruct-GGUF/tree/main"}, "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF"},
		{ollamaModelRequest{Model: "https://huggingface.co/bartowski/Llama-3.2-1B-Instruct-GGUF/blob/main/Llama-3.2-1B-Instruct-Q4_K_M.gguf"}, "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M"},
		{ollamaModelRequest{HFURL: "https://huggingface.co/org/repo/raw/main/model.Q8_0.gguf?download=true"}, "hf.co/org/repo:Q8_0"},
		{ollamaModelRequest{Model: "https://huggingface.co/org/repo/resolve/main/model-IQ4_XS.gguf"}, "hf.co/org/repo:IQ4_XS"},
		{ollamaModelRequest{Model: "https://huggingface.co/org/repo/resolve/main/model-Q4_K_M-00001-of-00002.gguf"}, "hf.co/org/repo"},
		{ollamaModelRequest{Model: "https://huggingface.co/org/repo/blob/main/README.md", Quant: "Q5_K_M"}, "hf.co/org/repo:Q5_K_M"},
		{ollamaModelRequest{Model: "https://hf.co/org/repo:Q4_K_M"}, "hf.co/org/repo:Q4_K_M"},
		{ollamaModelRequest{Model: "huggingface.co/org/repo/tree/main"}, "hf.co/org/repo"},
	}
	for _, test := range cases {
		got, err := normalizeOllamaHFModel(test.payload)
		if err != nil || got != test.want {
			t.Fatalf("%+v: got %q, %v; want %q", test.payload, got, err, test.want)
		}
	}
	for _, bad := range []string{"https://huggingface.co/org", "https://huggingface.co/"} {
		if got, err := normalizeOllamaHFModel(ollamaModelRequest{Model: bad}); err == nil {
			t.Fatalf("%q was accepted as %q", bad, got)
		}
	}
}

func TestHFSearchForAPastedURLSearchesTheRepository(t *testing.T) {
	var mu sync.Mutex
	var searched []string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		searched = append(searched, r.URL.Query().Get("search"))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "org/repo"}})
	}))
	t.Cleanup(hub.Close)
	previous := hfBaseURL
	hfBaseURL = hub.URL
	t.Cleanup(func() { hfBaseURL = previous })
	bridge := newRouteTestBridge(t, Config{})

	for _, q := range []string{
		"https%3A%2F%2Fhuggingface.co%2Forg%2Frepo%2Ftree%2Fmain",
		"https%3A%2F%2Fhuggingface.co%2Forg%2Frepo%2Fblob%2Fmain%2Fmodel-Q4_K_M.gguf",
		"hf.co%2Forg%2Frepo%3AQ4_K_M",
	} {
		rec := serveHandler(bridge.handleRouterHFSearch, http.MethodGet, "/router/hf/search?q="+q, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, got := range searched {
		if got != "org/repo" {
			t.Fatalf("searched for %q, want org/repo (all: %v)", got, searched)
		}
	}
}
