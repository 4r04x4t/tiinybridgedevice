package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCircuitBreakerOpensAndHalfOpensOneProbe(t *testing.T) {
	circuits := NewCircuitBreakers()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	circuits.now = func() time.Time { return now }
	target := "http://device.test:11435/v1/chat/completions"
	for index := 0; index < circuitFailureThreshold; index++ {
		circuits.Record(target, false)
	}
	if allowed, _ := circuits.Allow(target); allowed {
		t.Fatal("open circuit allowed request")
	}
	now = now.Add(circuitOpenDuration + time.Second)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("half-open circuit rejected first probe")
	}
	if allowed, _ := circuits.Allow(target); allowed {
		t.Fatal("half-open circuit allowed concurrent probe")
	}
	circuits.Record(target, true)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("successful probe did not close circuit")
	}
}

func TestOpenCircuitUsesFallbackModel(t *testing.T) {
	var primaryInference atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/running":
			_, _ = w.Write([]byte(`{"running":["large"]}`))
		case "/v1/chat/completions":
			primaryInference.Add(1)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "primary unavailable"})
		case "/api/v1/auths/signin":
			// hf.co/ fallbacks need an OpenWebUI session; the device token
			// is never sent there.
			_, _ = w.Write([]byte(`{"token":"owui-session"}`))
		case "/api/v1/auths/admin/config":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer primary.Close()
	var fallbackCalls atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"degraded ok"}}]}`))
	}))
	defer fallback.Close()
	_, fallbackPort, _ := net.SplitHostPort(strings.TrimPrefix(fallback.URL, "http://"))
	bridge, err := newBridge(Config{
		DeviceIP:          strings.TrimPrefix(primary.URL, "http://"),
		OpenAIUpstream:    primary.URL + "/v1",
		AnthropicUp:       primary.URL,
		OllamaUp:          primary.URL,
		OllamaPort:        fallbackPort,
		FallbackChain:     "large>hf.co/owner/small:Q4_K_M",
		Timeout:           time.Second,
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "placeholder-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < circuitFailureThreshold; index++ {
		bridge.circuits.Record(primary.URL+"/v1/chat/completions", false)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"large","messages":[{"role":"user","content":"hi"}]}`))
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("degraded response = %d %s", recorder.Code, recorder.Body.String())
	}
	if primaryInference.Load() != 0 || fallbackCalls.Load() != 1 {
		t.Fatalf("primary/fallback calls = %d/%d", primaryInference.Load(), fallbackCalls.Load())
	}
	if recorder.Header().Get("X-Tiiny-Degraded") != "true" ||
		recorder.Header().Get("X-Tiiny-Served-By") != "local:hf.co/owner/small:Q4_K_M" {
		t.Fatalf("headers = %v", recorder.Header())
	}
}
