package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// ollamaStateFake answers Ollama's /api/ps and /api/generate behind the
// OpenWebUI proxy and hands every other path to fakeHFDevice (sign-in).
type ollamaStateFake struct {
	fakeHFDevice
	genStatus int    // non-zero: /ollama/api/generate fails with it
	genBody   string // body of a failing generate reply

	mu        sync.Mutex
	generates []map[string]any
	psAuth    string
}

const ollamaPSBody = `{"models":[{"name":"` + hfTestModel + `","model":"` + hfTestModel +
	`","size":4800000000,"size_vram":0,"expires_at":"2026-12-10T12:30:00Z"}]}`

func (f *ollamaStateFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/ollama/api/ps":
		f.mu.Lock()
		f.psAuth = r.Header.Get("Authorization")
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ollamaPSBody))
	case "/ollama/api/generate":
		f.serveGenerate(w, r)
	default:
		f.fakeHFDevice.ServeHTTP(w, r)
	}
}

func (f *ollamaStateFake) serveGenerate(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.generates = append(f.generates, body)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer owui-session" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.genStatus != 0 {
		w.WriteHeader(f.genStatus)
		_, _ = w.Write([]byte(f.genBody))
		return
	}
	_, _ = w.Write([]byte(`{"model":"` + hfTestModel + `","response":"","done":true,"done_reason":"load","load_duration":1500000000}`))
}

func (f *ollamaStateFake) lastGenerate(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.generates) == 0 {
		t.Fatal("no /ollama/api/generate request was made")
	}
	return f.generates[len(f.generates)-1]
}

func newOllamaStateBridge(t *testing.T, fake *ollamaStateFake) *Bridge {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	resetModelsCache(t)
	bridge := newRouteTestBridge(t, Config{DeviceIP: base.Host, OllamaPort: base.Port(),
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret})
	bridge.auth.Set(testDeviceToken)
	return bridge
}

func serveLAN(bridge *Bridge, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := lanTestRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	bridge.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Type == "" {
		t.Fatalf("not an OpenAI error: %s", rec.Body.String())
	}
	return body.Error.Code
}

// GET /router/hf/ollama/ps lists the loaded models from Ollama's /api/ps,
// signed with the OpenWebUI session, never the device token.
func TestHFOllamaPSListsLoadedModels(t *testing.T) {
	fake := &ollamaStateFake{}
	bridge := newOllamaStateBridge(t, fake)
	rec := serveLAN(bridge, http.MethodGet, "/router/hf/ollama/ps", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	for _, word := range []string{hfTestModel, "size_vram", "expires_at"} {
		if !strings.Contains(rec.Body.String(), word) {
			t.Fatalf("reply lacks %q: %s", word, rec.Body.String())
		}
	}
	if fake.psAuth != "Bearer owui-session" || fake.deviceTokenLeak() != "" {
		t.Fatalf("ps was not signed with the OpenWebUI session only: %q", fake.psAuth)
	}
}

// POST /router/hf/ollama/load sends an empty prompt with keep_alive (30m by
// default) and answers once the model is loaded.
func TestHFOllamaLoadKeepsTheModelLoaded(t *testing.T) {
	cases := []struct{ body, keepAlive string }{
		{`{"model":"` + hfTestModel + `"}`, "30m"},
		{`{"model":"` + hfTestModel + `","keep_alive":"2h"}`, "2h"},
	}
	for _, tc := range cases {
		fake := &ollamaStateFake{}
		bridge := newOllamaStateBridge(t, fake)
		rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/load", tc.body)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"loaded":true`) {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		sent := fake.lastGenerate(t)
		if sent["model"] != hfTestModel || sent["prompt"] != "" || sent["keep_alive"] != tc.keepAlive || sent["stream"] != false {
			t.Fatalf("generate body = %v", sent)
		}
	}
}

// Ollama parses a keep_alive string as a Go duration, which needs a unit: it
// refuses "-1" and "30". The MCP schema, the CLI and Telegram can only send
// strings, so the bridge turns them into what Ollama reads.
func TestHFOllamaLoadSendsAKeepAliveOllamaReads(t *testing.T) {
	cases := []struct {
		keepAlive string // as in the request's JSON
		want      any
	}{
		{`"-1"`, float64(-1)},
		{`" -1 "`, float64(-1)},
		{`-1`, float64(-1)},
		{`"30"`, "30s"},
		{`"1.5"`, "1.5s"},
		{`30`, float64(30)},
		{`"1h30m"`, "1h30m"},
		{`null`, "30m"},
	}
	for _, tc := range cases {
		fake := &ollamaStateFake{}
		bridge := newOllamaStateBridge(t, fake)
		rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/load", `{"model":"`+hfTestModel+`","keep_alive":`+tc.keepAlive+`}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("keep_alive %s: status %d: %s", tc.keepAlive, rec.Code, rec.Body.String())
		}
		sent := fake.lastGenerate(t)["keep_alive"]
		if sent != tc.want {
			t.Errorf("keep_alive %s was sent as %#v, want %#v", tc.keepAlive, sent, tc.want)
		}
		if text, isText := sent.(string); isText {
			if _, err := time.ParseDuration(text); err != nil {
				t.Errorf("keep_alive %s: Ollama refuses it: %v", tc.keepAlive, err)
			}
		}
	}
}

// POST /router/hf/ollama/unload sends keep_alive 0.
func TestHFOllamaUnloadSendsKeepAliveZero(t *testing.T) {
	fake := &ollamaStateFake{}
	bridge := newOllamaStateBridge(t, fake)
	rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/unload", `{"model":"`+hfTestModel+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unloaded":true`) {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if sent := fake.lastGenerate(t); sent["keep_alive"] != float64(0) {
		t.Fatalf("keep_alive = %v, want 0", sent["keep_alive"])
	}
}

// A model larger than the free RAM gets a clear error with Ollama's numbers.
func TestHFOllamaLoadTooLargeForMemory(t *testing.T) {
	fake := &ollamaStateFake{genStatus: http.StatusInternalServerError,
		genBody: `{"error":"model requires more system memory (61.3 GiB) than is available (7.4 GiB)"}`}
	bridge := newOllamaStateBridge(t, fake)
	rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/load", `{"model":"`+hfTestModel+`"}`)
	if rec.Code != http.StatusInsufficientStorage || errorCode(t, rec) != "model_too_large_for_memory" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorMentions(t, rec, "61.3 GiB", "7.4 GiB", "tiiny_model_control", "/router/hf/ollama/unload")
}

// The same memory error on a chat request gets the same clear code.
func TestHFChatTooLargeForMemory(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusInternalServerError,
		chatBody: `{"detail":"model requires more system memory (61.3 GiB) than is available (7.4 GiB)"}`}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusInsufficientStorage || errorCode(t, rec) != "model_too_large_for_memory" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

// Wrong methods and bodies answer in the OpenAI shape.
func TestHFOllamaStateRoutesRefuseBadRequests(t *testing.T) {
	bridge := newOllamaStateBridge(t, &ollamaStateFake{})
	cases := []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/router/hf/ollama/ps", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/router/hf/ollama/load", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/router/hf/ollama/unload", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/router/hf/ollama/load", `{}`, http.StatusBadRequest},
		{http.MethodPost, "/router/hf/ollama/load", `{"model":"` + hfTestModel + `","keep_alive":"soon"}`, http.StatusBadRequest},
		{http.MethodPost, "/router/hf/ollama/unload", `{"model":""}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := serveLAN(bridge, tc.method, tc.path, tc.body)
		if rec.Code != tc.status {
			t.Fatalf("%s %s %s: status %d, want %d: %s", tc.method, tc.path, tc.body, rec.Code, tc.status, rec.Body.String())
		}
		errorCode(t, rec)
	}
}

// Load and unload change the device and are audited; all three are admin.
func TestHFOllamaStateRoutesAreAdminAndAudited(t *testing.T) {
	for _, path := range []string{"/router/hf/ollama/load", "/router/hf/ollama/unload"} {
		if !auditedChangePaths[path] {
			t.Fatalf("%s is not audited", path)
		}
	}
	if !isLongRunningAdminRoute("/router/hf/ollama/load") {
		t.Fatal("a model load holds the short admin queue for minutes")
	}
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	for _, path := range []string{"/router/hf/ollama/ps", "/router/hf/ollama/load", "/router/hf/ollama/unload"} {
		rec := authTestRequest(bridge, http.MethodGet, path, "", "", lanTestRemoteAddr)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Fatalf("%s without a token: status %d", path, rec.Code)
		}
	}
}

// The MCP tools reach the routes; ps is read-only, load and unload change
// the device, and all three need the admin token.
func TestHFOllamaStateMCPTools(t *testing.T) {
	fake := &ollamaStateFake{}
	bridge := newOllamaStateBridge(t, fake)
	calls := map[string]map[string]any{
		"tiiny_hf_ps":     {},
		"tiiny_hf_load":   {"model": hfTestModel, "keep_alive": "10m"},
		"tiiny_hf_unload": {"model": hfTestModel},
	}
	for name, args := range calls {
		text, isError := hfToolText(t, callMCPTool(t, bridge, "", name, args))
		if isError || !strings.Contains(text, hfTestModel) {
			t.Fatalf("%s: isError=%v %q", name, isError, text)
		}
		if !mcpToolNeedsAdmin(name, args) {
			t.Fatalf("%s must need the admin token", name)
		}
	}
	if mcpToolSideEffect("tiiny_hf_ps", nil) || !mcpToolSideEffect("tiiny_hf_load", nil) || !mcpToolSideEffect("tiiny_hf_unload", nil) {
		t.Fatal("ps must be read-only, load and unload side-effecting")
	}
	if sent := fake.lastGenerate(t); sent["keep_alive"] != float64(0) && sent["keep_alive"] != "10m" {
		t.Fatalf("generate body = %v", sent)
	}
}
