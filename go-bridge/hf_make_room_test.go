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
)

const memoryRefusal = `{"error":"model requires more system memory (8.0 GiB) than is available (3.0 GiB)"}`

// roomFake is a Tiiny whose Ollama refuses the first refuseFirst inference
// requests for lack of RAM and then serves them, with two other hf.co
// models loaded, one NPU model and three web apps running.
type roomFake struct {
	fakeHFDevice
	refuseFirst int
	refusal     string
	psBody      string
	sysStatus   string

	mu    sync.Mutex
	calls []string // "unload <model>", "npu-stop <id>", "webapp-stop <name>"
}

const roomPSBody = `{"models":[` +
	`{"name":"hf.co/a/late:Q4","size":4294967296,"expires_at":"2026-12-10T13:00:00Z"},` +
	`{"name":"hf.co/b/early:Q4","size":6442450944,"expires_at":"2026-12-10T12:00:00Z"}]}`

func (f *roomFake) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *roomFake) refuse() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuseFirst > 0 {
		f.refuseFirst--
		return true
	}
	return false
}

func (f *roomFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/ollama/api/ps":
		_, _ = w.Write([]byte(f.psBody))
	case "/api/v1/sys/status":
		_, _ = w.Write([]byte(f.sysStatus))
	case "/api/v1/models/running":
		_, _ = w.Write([]byte(`{"data":[{"id":"Qwen-native","status":"running"}]}`))
	case "/api/v1/models/Qwen-native/stop":
		f.record("npu-stop Qwen-native")
	case "/api/v1/webapp/running":
		_, _ = w.Write([]byte(`[{"app_container_name":"wa-openwebui","status":"running"},` +
			`{"app_container_name":"wa-openwebui-ollama","status":"running"},{"app_container_name":"wa-comfy","status":"running"}]`))
	case "/api/v1/webapp/stop":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.record("webapp-stop " + body["app_container_name"])
	case "/ollama/api/generate", "/ollama/v1/chat/completions":
		f.serveInference(w, r)
	default:
		f.fakeHFDevice.ServeHTTP(w, r)
	}
}

func (f *roomFake) serveInference(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if keep, ok := body["keep_alive"].(float64); ok && keep == 0 {
		f.record("unload " + body["model"].(string))
		_, _ = w.Write([]byte(`{"done":true,"done_reason":"unload"}`))
		return
	}
	if f.refuse() {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(f.refusal))
		return
	}
	if r.URL.Path == "/ollama/api/generate" {
		_, _ = w.Write([]byte(`{"done":true,"done_reason":"load","load_duration":1000000}`))
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	f.fakeHFDevice.serveChat(w, r, string(raw))
}

func (f *roomFake) callList() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func newRoomFake() *roomFake {
	return &roomFake{refuseFirst: 1, refusal: memoryRefusal, psBody: roomPSBody,
		sysStatus: `{"memory":{"mem_total":33342300160,"mem_used":30000000000}}`}
}

func newRoomBridge(t *testing.T, fake *roomFake, mode string) *Bridge {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	resetModelsCache(t)
	bridge := newRouteTestBridge(t, Config{DeviceIP: base.Host, OllamaPort: base.Port(), HFMakeRoom: mode,
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret})
	bridge.auth.Set(testDeviceToken)
	return bridge
}

// Default mode: the other Ollama model that expires first is unloaded (it
// alone frees enough), the request is retried once, and the reply says so.
func TestHFMakeRoomUnloadsOtherOllamaModels(t *testing.T) {
	fake := newRoomFake()
	bridge := newRoomBridge(t, fake, "")
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if calls := fake.callList(); calls != "unload hf.co/b/early:Q4" {
		t.Fatalf("calls = %q, want only the early model unloaded", calls)
	}
	if freed := rec.Header().Get(hfFreedHeader); !strings.Contains(freed, "hf.co/b/early:Q4") {
		t.Fatalf("%s header = %q", hfFreedHeader, freed)
	}
	if !strings.Contains(rec.Body.String(), `"tiiny_freed"`) || !strings.Contains(rec.Body.String(), "HFOK") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}

// Mode all also stops the NPU models and the web apps other than OpenWebUI
// and its Ollama when unloading Ollama models is not enough.
func TestHFMakeRoomAllStopsNPUAndWebApps(t *testing.T) {
	fake := newRoomFake()
	fake.psBody = `{"models":[]}`
	bridge := newRoomBridge(t, fake, hfMakeRoomAll)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if calls := fake.callList(); calls != "npu-stop Qwen-native,webapp-stop wa-comfy" {
		t.Fatalf("calls = %q", calls)
	}
	assertHeaderMentions(t, rec, "stopped NPU model Qwen-native", "stopped web app wa-comfy")
}

// Mode ollama never touches NPU models or web apps.
func TestHFMakeRoomOllamaModeLeavesTheNPUAlone(t *testing.T) {
	fake := newRoomFake()
	fake.psBody = `{"models":[]}`
	bridge := newRoomBridge(t, fake, hfMakeRoomOllama)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusInsufficientStorage || fake.callList() != "" {
		t.Fatalf("status %d calls %q: %s", rec.Code, fake.callList(), rec.Body.String())
	}
}

// A model larger than the Tiiny's whole RAM, or mode off, frees nothing.
func TestHFMakeRoomRefusesWithoutFreeing(t *testing.T) {
	cases := map[string]*roomFake{"off": newRoomFake(), "ollama": newRoomFake()}
	cases["ollama"].refusal = `{"error":"model requires more system memory (61.3 GiB) than is available (7.4 GiB)"}`
	for mode, fake := range cases {
		bridge := newRoomBridge(t, fake, mode)
		rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
		if rec.Code != http.StatusInsufficientStorage || errorCode(t, rec) != "model_too_large_for_memory" {
			t.Fatalf("%s: status %d: %s", mode, rec.Code, rec.Body.String())
		}
		if calls := fake.callList(); calls != "" {
			t.Fatalf("%s: freed %q", mode, calls)
		}
	}
}

// The load route and the MCP chat make room too and report it.
func TestHFMakeRoomOnLoadAndMCPChat(t *testing.T) {
	fake := newRoomFake()
	bridge := newRoomBridge(t, fake, "")
	rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/load", `{"model":"`+hfTestModel+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"freed"`) {
		t.Fatalf("load: status %d: %s", rec.Code, rec.Body.String())
	}
	fake = newRoomFake()
	bridge = newRoomBridge(t, fake, "")
	text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_chat", map[string]any{"prompt": "hi", "model": hfTestModel}))
	if isError || !strings.Contains(text, "HFOK") || !strings.Contains(text, "freed memory") || !strings.Contains(text, "hf.co/b/early:Q4") {
		t.Fatalf("isError=%v text=%q", isError, text)
	}
}

// POST /router/hf/ollama/unload {"all":true} unloads every loaded model.
func TestHFUnloadAllFreesEveryOllamaModel(t *testing.T) {
	fake := newRoomFake()
	bridge := newRoomBridge(t, fake, "")
	rec := serveLAN(bridge, http.MethodPost, "/router/hf/ollama/unload", `{"all":true}`)
	if rec.Code != http.StatusOK || fake.callList() != "unload hf.co/b/early:Q4,unload hf.co/a/late:Q4" {
		t.Fatalf("status %d calls %q: %s", rec.Code, fake.callList(), rec.Body.String())
	}
}

func TestHFMakeRoomSettingIsValidated(t *testing.T) {
	if _, err := newBridge(Config{HFMakeRoom: "everything", OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp: "http://127.0.0.1:1", OllamaUp: "http://127.0.0.1:1"}); err == nil {
		t.Fatal("an unknown --hf-make-room value was accepted")
	}
	for raw, want := range map[string]int64{"61.3 GiB": 65820373811, "7 GB": 7e9, "512 MiB": 512 << 20} {
		if got, ok := parseMemSize(raw); !ok || got != want {
			t.Fatalf("parseMemSize(%q) = %d, want %d", raw, got, want)
		}
	}
}

func assertHeaderMentions(t *testing.T, rec *httptest.ResponseRecorder, words ...string) {
	t.Helper()
	header := rec.Header().Get(hfFreedHeader)
	for _, word := range words {
		if !strings.Contains(header, word) {
			t.Fatalf("%s = %q lacks %q", hfFreedHeader, header, word)
		}
	}
}
