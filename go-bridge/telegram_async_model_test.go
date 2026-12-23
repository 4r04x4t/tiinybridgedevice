package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// coldModelDevice has model-a installed but not running: a chat works only
// after the start call, as after the idle unload.
type coldModelDevice struct {
	mu      sync.Mutex
	started bool
	onChat  func()
}

func (d *coldModelDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	status, reply := http.StatusOK, `{}`
	switch r.URL.Path {
	case "/v1/models":
		reply = `{"object":"list","data":[]}`
	case "/api/v1/models":
		reply = `{"data":[{"id":"model-a","fullname":"model-a","type":"Text Generation","status":"installed"}]}`
	case "/api/v1/models/running":
		reply = `{"data":[]}`
		if d.started {
			reply = `{"data":[{"id":"model-a","fullname":"model-a","status":"running"}]}`
		}
	case "/api/v1/models/model-a/start":
		d.started = true
	case "/v1/chat/completions":
		status, reply = d.chat()
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(reply))
}

func (d *coldModelDevice) chat() (int, string) {
	if d.onChat != nil {
		d.onChat()
	}
	if !d.started {
		return http.StatusBadRequest, `{"error":{"message":"model model-a is not running"}}`
	}
	return http.StatusOK, `{"choices":[{"message":{"role":"assistant","content":"answer from model-a"}}]}`
}

func newColdModelBridge(t *testing.T, device *coldModelDevice) *Bridge {
	t.Helper()
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	resetModelsCache(t)
	return newRouteTestBridge(t, Config{
		DeviceIP: strings.TrimPrefix(server.URL, "http://"), TGToken: "test-bot-token", TGAllowedUsers: "7", Timeout: 5 * time.Second,
	})
}

// runAsyncTelegramJob posts one detached job, waits for it and returns what
// it sent to Telegram.
func runAsyncTelegramJob(t *testing.T, bridge *Bridge, body string) string {
	t.Helper()
	resetTelegramAsyncSlots(t)
	telegram := &telegramCapture{}
	useTelegramClient(t, telegram.client())
	if rec := postAsyncTelegramJob(bridge, body); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	waitTelegramAsyncIdle(t)
	return telegram.texts()
}

// tgcloud sends every plain chat message as a detached job, by default without
// a model. The job must start an installed model that is not running, as the
// same request without the Telegram header does.
func TestTelegramAsyncStartsAModelThatIsNotRunning(t *testing.T) {
	for name, model := range map[string]string{"named model": "model-a", "no model": ""} {
		t.Run(name, func(t *testing.T) {
			bridge := newColdModelBridge(t, &coldModelDevice{})
			got := runAsyncTelegramJob(t, bridge, `{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`)
			if !strings.Contains(got, "answer from model-a") {
				t.Fatalf("Telegram got %q, want the model's answer", got)
			}
		})
	}
}

// A detached job holds the inference slot while the model works: the idle
// unload would otherwise stop the model in the middle of the answer.
func TestTelegramAsyncHoldsTheInferenceSlot(t *testing.T) {
	device := &coldModelDevice{started: true}
	bridge := newColdModelBridge(t, device)
	busy := func() bool {
		bridge.state.mu.RLock()
		defer bridge.state.mu.RUnlock()
		return bridge.state.npuBusy
	}
	busyDuringChat := false
	device.onChat = func() { busyDuringChat = busy() }

	runAsyncTelegramJob(t, bridge, `{"model":"model-a","messages":[{"role":"user","content":"hi"}]}`)

	device.mu.Lock()
	defer device.mu.Unlock()
	if !busyDuringChat || busy() {
		t.Fatalf("slot held during the chat = %v, after the job = %v; want true, false", busyDuringChat, busy())
	}
}

// hf.co/ models run in the OpenWebUI backend, never on the native API.
func TestTelegramAsyncRoutesHFModels(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{TGToken: "test-bot-token", TGAllowedUsers: "7", Timeout: 5 * time.Second})

	got := runAsyncTelegramJob(t, bridge, `{"model":"`+hfTestModel+`","messages":[{"role":"user","content":"hi"}]}`)

	backend, native := len(fake.seen("/ollama/v1/chat/completions")), len(fake.seen("/v1/chat/completions"))
	if backend != 1 || native != 0 || !strings.Contains(got, "HFOK") {
		t.Fatalf("chats: hf.co/ backend %d, native API %d, want 1 and 0; Telegram got %q", backend, native, got)
	}
	if path := fake.deviceTokenLeak(); path != "" {
		t.Fatalf("%s received the device token", path)
	}
}
