package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	testMiB = int64(1024 * 1024)
	testGiB = 1024 * testMiB
)

// preflightHub is a fake HuggingFace API: repo name -> GGUF files and sizes.
var preflightHub = map[string]map[string]int64{
	"org/mixed":         {"model-Q4_K_M.gguf": 500 * testMiB, "model-Q8_0.gguf": 5 * testGiB},
	"org/nosize":        {"model-Q4_K_M.gguf": 0},
	"org/big":           {"model-Q4_K_M.gguf": 3 * testGiB, "model-Q8_0.gguf": 5 * testGiB},
	"org/noq4":          {"model-Q5_K_M.gguf": 500 * testMiB, "model-Q8_0.gguf": 5 * testGiB},
	"org/sharded":       {"model-Q4_K_M-00001-of-00002.gguf": 400 * testMiB, "model-Q4_K_M-00002-of-00002.gguf": 400 * testMiB},
	"org/shardednosize": {"model-Q4_K_M-00001-of-00002.gguf": 0, "model-Q4_K_M-00002-of-00002.gguf": 0},
}

type preflightDevice struct {
	mu    sync.Mutex
	pulls []string
}

func (d *preflightDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/v1/auths/signin":
		_, _ = w.Write([]byte(`{"token":"session"}`))
	case "/ollama/api/pull":
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		d.mu.Lock()
		d.pulls = append(d.pulls, body.Model)
		d.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"success"}`))
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func (d *preflightDevice) pulled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.pulls...)
}

func newPreflightBridge(t *testing.T) (*Bridge, *preflightDevice) {
	t.Helper()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		files, ok := preflightHub[strings.TrimPrefix(r.URL.Path, "/api/models/")]
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		siblings := []map[string]any{}
		for name, size := range files {
			siblings = append(siblings, map[string]any{"rfilename": name, "size": size})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"siblings": siblings})
	}))
	t.Cleanup(hub.Close)
	previousHub := hfBaseURL
	hfBaseURL = hub.URL
	hfOracleMu.Lock()
	hfOracleCache = map[string]hfResolveResult{}
	hfOracleMu.Unlock()
	t.Cleanup(func() { hfBaseURL = previousHub })

	device := &preflightDevice{}
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: base.Host, OllamaPort: base.Port(), OllamaMaxModelGB: 1,
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password",
	})
	return bridge, device
}

func pullHF(bridge *Bridge, body string) *httptest.ResponseRecorder {
	return serveHandler(bridge.handleRouterHFOllamaPull, http.MethodPost, "/router/hf/ollama/pull", body)
}

func TestHFPullChecksTheFileThatWillBePulled(t *testing.T) {
	bridge, device := newPreflightBridge(t)

	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/mixed:Q8_0"}`), http.StatusBadRequest, "model_too_large")
	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/mixed","quantization":"q8_0"}`), http.StatusBadRequest, "model_too_large")
	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/big"}`), http.StatusBadRequest, "model_too_large")
	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/sharded:Q4_K_M"}`), http.StatusBadRequest, "sharded_gguf_unsupported")
	if pulls := device.pulled(); len(pulls) != 0 {
		t.Fatalf("a pull was started for a file that does not fit: %v", pulls)
	}

	for _, body := range []string{`{"model":"hf.co/org/mixed:Q4_K_M"}`, `{"model":"hf.co/org/mixed"}`} {
		if rec := pullHF(bridge, body); rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body = %s", body, rec.Code, rec.Body.String())
		}
	}
	if pulls := device.pulled(); len(pulls) != 2 {
		t.Fatalf("pulls of the fitting file = %v, want 2", pulls)
	}
}

func TestHFPullFailsClosedWhenTheCheckCannotRun(t *testing.T) {
	bridge, device := newPreflightBridge(t)
	unverifiable := []string{
		`{"model":"hf.co/org/nosize:Q4_K_M"}`,  // size not published
		`{"model":"hf.co/org/missing:Q4_K_M"}`, // HuggingFace answers with an error
		`{"model":"hf.co/org/mixed:Q2_K"}`,     // no such quantisation in the repository
		`{"model":"hf.co/org/noq4"}`,           // no tag and no default file: the pulled file is unknown
	}
	for _, body := range unverifiable {
		rec := pullHF(bridge, body)
		assertOpenAIErrorReply(t, rec, http.StatusConflict, "hf_preflight_unverified")
		if !strings.Contains(rec.Body.String(), "skip_preflight") {
			t.Fatalf("%s: the reply does not say how to override the check: %s", body, rec.Body.String())
		}
	}
	if pulls := device.pulled(); len(pulls) != 0 {
		t.Fatalf("a pull was started although the check could not run: %v", pulls)
	}

	rec := pullHF(bridge, `{"model":"hf.co/org/nosize:Q4_K_M","skip_preflight":true}`)
	if rec.Code != http.StatusOK || len(device.pulled()) != 1 {
		t.Fatalf("explicit override did not start the pull: %d %s", rec.Code, rec.Body.String())
	}
}

func TestHFResolveDoesNotCallUnknownSizesFitting(t *testing.T) {
	bridge, _ := newPreflightBridge(t)
	rec := serveHandler(bridge.handleRouterHFResolve, http.MethodGet, "/router/hf/resolve?repo=org/nosize", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"ollama_runnable"`) || !strings.Contains(rec.Body.String(), `"unverified"`) {
		t.Fatalf("a repository without published sizes was reported as fitting: %s", rec.Body.String())
	}
	rec = serveHandler(bridge.handleRouterHFResolve, http.MethodGet, "/router/hf/resolve?repo=org/mixed", "")
	if !strings.Contains(rec.Body.String(), `"ollama_runnable"`) {
		t.Fatalf("a repository with a fitting file lost its verdict: %s", rec.Body.String())
	}
}

func TestHFShardedReportsGroupsWithoutAPublishedSize(t *testing.T) {
	bridge, _ := newPreflightBridge(t)
	rec := serveHandler(bridge.handleRouterHFOllamaSharded, http.MethodPost, "/router/hf/ollama/sharded", `{"repo":"org/shardednosize","quant":"Q4_K_M"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"size_unverified":["model-Q4_K_M"]`) {
		t.Fatalf("unknown shard sizes were passed off as checked: %d %s", rec.Code, rec.Body.String())
	}
	rec = serveHandler(bridge.handleRouterHFOllamaSharded, http.MethodPost, "/router/hf/ollama/sharded", `{"repo":"org/sharded","quant":"Q4_K_M"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"size_unverified":[]`) {
		t.Fatalf("known shard sizes were reported as unverified: %d %s", rec.Code, rec.Body.String())
	}
}
