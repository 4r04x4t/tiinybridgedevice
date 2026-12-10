package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// slowHFHandler holds back the headers of every OpenWebUI chat reply for
// delay, as Ollama does while it loads a model on the Tiiny's CPUs.
type slowHFHandler struct {
	fake  *fakeHFDevice
	delay time.Duration
}

func (h slowHFHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ollama/v1/chat/completions" || r.URL.Path == "/ollama/api/generate" {
		select {
		case <-time.After(h.delay):
		case <-r.Context().Done():
			return
		}
	}
	h.fake.ServeHTTP(w, r)
}

// newSlowHFBridge is newFakeHFBridge with a fake whose chat replies start
// after delay.
func newSlowHFBridge(t *testing.T, fake *fakeHFDevice, delay time.Duration, cfg Config) *Bridge {
	t.Helper()
	server := httptest.NewServer(slowHFHandler{fake: fake, delay: delay})
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	cfg.DeviceIP = base.Host
	cfg.OllamaPort = base.Port()
	cfg.OpenWebUIEmail = "owui-test@example.invalid"
	cfg.OpenWebUIPassword = fakeHFSignInSecret
	resetModelsCache(t)
	bridge := newRouteTestBridge(t, cfg)
	bridge.auth.Set(testDeviceToken)
	return bridge
}

// An hf.co/ chat waits for a loading model longer than the general upstream
// header timeout: it has its own, longer one (--hf-timeout).
func TestHFChatOutlivesTheGeneralHeaderTimeout(t *testing.T) {
	cfg := Config{Timeout: 100 * time.Millisecond, HFTimeout: 5 * time.Second}
	bridge := newSlowHFBridge(t, &fakeHFDevice{}, 400*time.Millisecond, cfg)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorMentions(t, rec, "HFOK")
}

// When even the hf.co/ timeout runs out, the reply says the model is still
// loading and how to load and check it, not a raw http_502.
func TestHFChatTimeoutIsModelLoadingTimeout(t *testing.T) {
	cfg := Config{Timeout: 100 * time.Millisecond, HFTimeout: 300 * time.Millisecond}
	bridge := newSlowHFBridge(t, &fakeHFDevice{}, 3*time.Second, cfg)
	rec := serveBridge(bridge, http.MethodPost, "/v1/chat/completions", hfChatBody(false))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status %d, want 504: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Error.Code != "model_loading_timeout" {
		t.Fatalf("code %q, want model_loading_timeout: %s", body.Error.Code, rec.Body.String())
	}
	assertErrorMentions(t, rec, "/router/hf/ollama/load", "tiiny_hf_ps", "--hf-timeout")
}

// A zero HFTimeout (no flag in a test or an old config) still gets the long
// default rather than the general header timeout.
func TestHFTimeoutDefaultsToFifteenMinutes(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	wrapped, ok := bridge.upstreamClient("openwebui").Transport.(*hfMakeRoomTransport)
	var transport *http.Transport
	if ok {
		transport = wrapped.base
	}
	if !ok || transport.ResponseHeaderTimeout != defaultHFTimeout || defaultHFTimeout != 900*time.Second {
		t.Fatalf("hf.co/ header timeout = %v, want 900s", transport.ResponseHeaderTimeout)
	}
	native, _ := bridge.upstreamClient("tiiny").Transport.(*http.Transport)
	if native.ResponseHeaderTimeout != time.Second {
		t.Fatalf("native header timeout = %v, want the --timeout value", native.ResponseHeaderTimeout)
	}
}
