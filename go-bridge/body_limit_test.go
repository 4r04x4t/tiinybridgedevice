package main

import (
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// bodyLimitUpstream is a fake chat upstream that records the raw bodies it
// receives and answers every request with a small chat completion.
type bodyLimitUpstream struct {
	mu     sync.Mutex
	bodies [][]byte
}

func newBodyLimitUpstream(t *testing.T) (*bodyLimitUpstream, *httptest.Server) {
	t.Helper()
	upstream := &bodyLimitUpstream{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		upstream.mu.Lock()
		upstream.bodies = append(upstream.bodies, raw)
		upstream.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(server.Close)
	return upstream, server
}

func (u *bodyLimitUpstream) last(t *testing.T) []byte {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		t.Fatal("the upstream received no request")
	}
	return u.bodies[len(u.bodies)-1]
}

// countProxyRequestMarshals counts how often the proxy pipeline re-encodes a
// decoded inference request.
func countProxyRequestMarshals(t *testing.T) *int {
	t.Helper()
	count := 0
	previous := marshalProxyRequest
	marshalProxyRequest = func(v any) ([]byte, error) {
		count++
		return previous(v)
	}
	t.Cleanup(func() { marshalProxyRequest = previous })
	return &count
}

// guardrailTestBridge has the router's guardrail settings, so every chat
// request passes through applyTokenGuardrails.
func guardrailTestBridge(t *testing.T, upstreamURL string, maxBody int64) *Bridge {
	t.Helper()
	return newRouteTestBridge(t, Config{
		OpenAIUpstream:  upstreamURL + "/v1",
		AnthropicUp:     upstreamURL,
		ResponsesMode:   "translate",
		MaxOutputTokens: 4096,
		MaxContextChars: 48000,
		MaxBodyBytes:    maxBody,
	})
}

func TestUnchangedChatRequestIsForwardedByteForByte(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	marshals := countProxyRequestMarshals(t)
	// Unsorted keys and extra spaces: any re-encoding would change them.
	body := `{ "model": "test-model",  "max_tokens": 100, "messages": [ {"role": "user", "content": "hi"} ] }`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := string(upstream.last(t)); got != body {
		t.Fatalf("upstream body changed although no guardrail applied:\n got %s\nwant %s", got, body)
	}
	if *marshals != 0 {
		t.Fatalf("request was re-encoded %d times, want 0", *marshals)
	}
}

func TestChangedChatRequestIsEncodedOnceWithTheGuardrail(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	marshals := countProxyRequestMarshals(t)
	body := `{"model":"test-model","max_tokens":99999,"messages":[{"role":"user","content":"hi"}],` +
		`"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":{"type":"object"}}}}`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))

	var sent map[string]any
	if err := json.Unmarshal(upstream.last(t), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["max_tokens"] != float64(4096) {
		t.Fatalf("upstream max_tokens = %v, want the 4096 cap", sent["max_tokens"])
	}
	if *marshals != 1 {
		t.Fatalf("request was encoded %d times, want exactly 1", *marshals)
	}
}

func TestInjectedMaxTokensStillReachesTheUpstream(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))

	var sent map[string]any
	if err := json.Unmarshal(upstream.last(t), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["max_tokens"] != float64(4096) {
		t.Fatalf("upstream max_tokens = %v, want the injected 4096", sent["max_tokens"])
	}
}

func TestBodyOverTheConfiguredCapGets413(t *testing.T) {
	_, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 1024)
	big := `{"model":"test-model","input":"` + strings.Repeat("a", 2048) + `","messages":[{"role":"user","content":"hi"}]}`

	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/embeddings"} {
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(big)))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status = %d, want 413: %s", path, rec.Code, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), "request_too_large")
	}

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(big)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("anthropic: status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Type  string `json:"type"`
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Type != "error" || reply.Error.Type != "request_too_large" {
		t.Fatalf("anthropic: reply is not an Anthropic request_too_large error: %s", rec.Body.String())
	}
}

func TestBodyOverTheCapGets413WithWebTools(t *testing.T) {
	_, server := newBodyLimitUpstream(t)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1", WebTools: true, MaxBodyBytes: 1024})
	big := `{"model":"test-model","messages":[{"role":"user","content":"` + strings.Repeat("a", 2048) + `"}]}`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(big)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "request_too_large")
}

func TestBodyUnderTheCapIsAccepted(t *testing.T) {
	_, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 1024)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestMaxBodyBytesFlagAndEnvironment(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want int64
	}{
		{"default", "", nil, 4 * 1024 * 1024},
		{"environment", "1048576", nil, 1048576},
		{"flag wins over environment", "1048576", []string{"--max-body-bytes", "2048"}, 2048},
		{"invalid environment keeps the default", "lots", nil, 4 * 1024 * 1024},
		{"zero keeps the default", "0", nil, 4 * 1024 * 1024},
		{"negative keeps the default", "-5", nil, 4 * 1024 * 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TIINY_MAX_BODY_BYTES", tc.env)
			var cfg Config
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			registerBodyLimitFlag(fs, &cfg)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			bridge := &Bridge{cfg: cfg}
			if got := bridge.maxBodyBytes(); got != tc.want {
				t.Fatalf("maxBodyBytes() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestShippedInitScriptSetsAOneMiBBodyCap(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	if !strings.Contains(script, "\nTIINY_MAX_BODY_BYTES=\"1048576\"") {
		t.Error("init script does not set TIINY_MAX_BODY_BYTES=\"1048576\"")
	}
	if !strings.Contains(script, `env "TIINY_MAX_BODY_BYTES=$TIINY_MAX_BODY_BYTES"`) {
		t.Error("init script does not forward TIINY_MAX_BODY_BYTES to the service")
	}
}

func TestReleaseRequestKeepsOnlyWhatARepairNeeds(t *testing.T) {
	plain := &proxyPipeline{rawRequest: []byte("{}"), inferenceRequest: map[string]any{"model": "m"}}
	plain.releaseRequest()
	if plain.rawRequest != nil || plain.inferenceRequest != nil {
		t.Fatal("a request without tools or a schema must be dropped before the reply is read")
	}
	tools := &proxyPipeline{rawRequest: []byte("{}"), inferenceRequest: map[string]any{
		"model": "m", "tools": []any{map[string]any{"type": "function"}},
	}}
	tools.releaseRequest()
	if tools.rawRequest != nil || tools.inferenceRequest == nil {
		t.Fatal("a tool request must keep its decoded form for a repair call, and drop the raw body")
	}
}

func TestReleasingBodyForgetsItsBufferAfterTheLastByte(t *testing.T) {
	body := newReleasingBody([]byte("hello"))
	retry, err := body.getBody()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(body)
	if err != nil || string(raw) != "hello" {
		t.Fatalf("body = %q, %v", raw, err)
	}
	if body.buffered() {
		t.Fatal("the buffer is still referenced after the whole body was read")
	}
	if _, err := body.getBody(); err == nil {
		t.Fatal("GetBody after release must fail instead of sending an empty body")
	}
	if _, err := io.ReadAll(retry); err == nil {
		t.Fatal("a second copy read after release must fail instead of sending a short body")
	}
}
