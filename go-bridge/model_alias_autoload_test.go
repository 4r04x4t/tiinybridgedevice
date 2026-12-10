package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// aliasModelDevice is a fake Tiiny device whose OpenAI model list names
// aliases (as the real one does: "default" stands for the installed model).
// Only real model ids can be started; a start may fail for lack of memory
// until unload_all ran.
type aliasModelDevice struct {
	mu          sync.Mutex
	calls       []string
	ids         []string // installed model ids
	nativeList  string   // body of GET /api/v1/models
	openaiList  string   // body of GET /v1/models
	running     string
	needsUnload bool // a start fails with 409 until unload_all ran
}

func (f *aliasModelDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v1/models/running":
		_, _ = w.Write([]byte(`{"data":[` + f.running + `]}`))
	case r.URL.Path == "/api/v1/models":
		_, _ = w.Write([]byte(f.nativeList))
	case r.URL.Path == "/v1/models":
		_, _ = w.Write([]byte(f.openaiList))
	case r.URL.Path == "/api/v1/models/unload_all":
		f.running = ""
		f.needsUnload = false
		_, _ = w.Write([]byte(`{}`))
	case strings.HasSuffix(r.URL.Path, "/start"):
		f.start(w, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/models/"), "/start"))
	default:
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}
}

func (f *aliasModelDevice) start(w http.ResponseWriter, id string) {
	known := false
	for _, installed := range f.ids {
		known = known || installed == id
	}
	if !known {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"model not found"}`))
		return
	}
	if f.needsUnload {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"detail":"not enough memory"}`))
		return
	}
	f.running = `{"id":"` + id + `","status":"running"}`
	_, _ = w.Write([]byte(`{}`))
}

func (f *aliasModelDevice) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (f *aliasModelDevice) startCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var starts []string
	for _, c := range f.calls {
		if strings.HasSuffix(c, "/start") {
			starts = append(starts, c)
		}
	}
	return starts
}

const aliasTestModel = "huihui-ai/Huihui-Qwen3.6-35B-A3B-abliterated"

// newAliasDevice lists aliasTestModel with the alias "default" in both lists,
// and "default" also as a plain setting value, which once fooled the
// "is it installed" check.
func newAliasDevice() *aliasModelDevice {
	return &aliasModelDevice{
		ids: []string{aliasTestModel, "other-model"},
		nativeList: `{"data":[{"fullname":"` + aliasTestModel + `","aliases":["default"],"chat_template":"default"},` +
			`{"fullname":"other-model","chat_template":"default"}]}`,
		openaiList: `{"object":"list","data":[{"id":"` + aliasTestModel + `","object":"model","aliases":["default"]},` +
			`{"id":"other-model","object":"model"}]}`,
		running: `{"id":"other-model","status":"running"}`,
	}
}

func newAliasAutoloadBridge(t *testing.T, device *aliasModelDevice) *Bridge {
	t.Helper()
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	previousPause, previousPoll := modelSwapPause, modelPollInterval
	modelSwapPause, modelPollInterval = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { modelSwapPause, modelPollInterval = previousPause, previousPoll })
	return newRouteTestBridge(t, Config{
		DeviceIP:       strings.TrimPrefix(server.URL, "http://"),
		OpenAIUpstream: server.URL + "/v1",
	})
}

func TestAutoloadStartsTheModelAnAliasStandsFor(t *testing.T) {
	device := newAliasDevice()
	bridge := newAliasAutoloadBridge(t, device)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	bridge.ensureModelRunning(ctx, "default")

	starts := device.startCalls()
	want := "POST /api/v1/models/" + aliasTestModel + "/start"
	if len(starts) != 1 || starts[0] != want {
		t.Fatalf("start calls = %v, want only %q", starts, want)
	}
	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("unload_all calls = %d, want 0", n)
	}
}

func TestAutoloadUnknownModelDoesNotUnloadAndReturnsAtOnce(t *testing.T) {
	device := newAliasDevice()
	bridge := newAliasAutoloadBridge(t, device)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	started := time.Now()
	// "default" is no alias on this device, only a setting value.
	device.openaiList = `{"object":"list","data":[{"id":"other-model","object":"model"}]}`
	device.nativeList = `{"data":[{"fullname":"other-model","chat_template":"default"}]}`
	bridge.ensureModelRunning(ctx, "default")

	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("a model the device does not know unloaded every running model (%d unload_all calls)", n)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("waited %s for a model that cannot start", elapsed)
	}
}

func TestChatWithUnknownModelFailsFastWithOpenAIError(t *testing.T) {
	device := newAliasDevice()
	bridge := newAliasAutoloadBridge(t, device)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	body := `{"model":"no-such-model","messages":[{"role":"user","content":"hi"}]}`
	req := lanTestRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	started := time.Now()
	bridge.ServeHTTP(rec, req)

	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("request took %s, want a quick error", elapsed)
	}
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	if n := device.count("POST /api/v1/models/unload_all"); n != 0 {
		t.Fatalf("unload_all calls = %d, want 0", n)
	}
	if n := device.count("POST /v1/chat/completions"); n != 0 {
		t.Fatalf("the request was still forwarded to the device (%d calls)", n)
	}
}

func TestAutoloadAliasOfInstalledModelStillSwapsWhenMemoryIsShort(t *testing.T) {
	device := newAliasDevice()
	device.needsUnload = true
	bridge := newAliasAutoloadBridge(t, device)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	bridge.ensureModelRunning(ctx, "default")

	if n := device.count("POST /api/v1/models/unload_all"); n != 1 {
		t.Fatalf("unload_all calls = %d, want 1 for an installed model that needs the memory", n)
	}
	if n := device.count("POST /api/v1/models/" + aliasTestModel + "/start"); n != 2 {
		t.Fatalf("start calls by the real id = %d, want 2 (calls %v)", n, device.startCalls())
	}
}
