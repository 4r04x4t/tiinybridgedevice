package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// hfTestModel is a pulled HuggingFace GGUF as the Tiiny's Ollama names it.
const hfTestModel = "hf.co/o/m:Q4_K_M"

// fakeHFSignInSecret is the placeholder OpenWebUI credential of the tests.
const fakeHFSignInSecret = "placeholder-pw"

// fakeHFDevice plays the Tiiny device, its OpenWebUI backend and the Ollama
// behind it on one loopback server (the bridge uses the device port for
// OpenWebUI when the device address carries a port). Each field changes one
// answer; the zero value serves a pulled hf.co model that answers "HFOK".
type fakeHFDevice struct {
	mu sync.Mutex

	signInStatus int    // non-zero: /api/v1/auths/signin fails with it
	tagsStatus   int    // non-zero: /ollama/api/tags fails with it
	startStatus  int    // non-zero: /api/v1/webapp/start fails with it
	chatStatus   int    // non-zero: the chat endpoint fails with it
	chatBody     string // body of a failing chat reply
	rejectFirst  int    // answer this many chats with 401 (expired session)
	tagsAfter    int    // /ollama/api/tags fails until this many calls were made

	tagsCalls int
	requests  []fakeHFRequest
}

type fakeHFRequest struct {
	method string
	path   string
	auth   string
	body   string
}

func (f *fakeHFDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, fakeHFRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(raw)})
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/v1/account/auth":
		_, _ = w.Write([]byte(`{"code":0,"data":{"token":"` + testDeviceToken + `"}}`))
	case "/api/v1/auths/signin":
		f.serveSignIn(w)
	case "/ollama/api/tags":
		f.serveTags(w)
	case "/api/v1/webapp/start":
		f.serveStatus(w, f.startStatus, `{"code":0}`)
	case "/ollama/v1/chat/completions", "/ollama/v1/completions":
		f.serveChat(w, r, string(raw))
	case "/ollama/api/chat", "/ollama/api/generate":
		f.serveOllamaNative(w, r)
	case "/v1/chat/completions":
		// The native model has run out of memory: the fallback chain moves on.
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"out of memory"}}`))
	case "/api/v1/models/running":
		_, _ = w.Write([]byte(`{"data":[{"id":"Qwen-native","status":"running"}]}`))
	case "/v1/models", "/api/v1/models":
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"Qwen-native","object":"model"}]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"native: not found"}`))
	}
}

func (f *fakeHFDevice) serveSignIn(w http.ResponseWriter) {
	f.serveStatus(w, f.signInStatus, `{"token":"owui-session"}`)
}

func (f *fakeHFDevice) serveTags(w http.ResponseWriter) {
	f.tagsCalls++
	if f.tagsCalls <= f.tagsAfter {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	f.serveStatus(w, f.tagsStatus, `{"models":[{"name":"`+hfTestModel+`","model":"`+hfTestModel+`"}]}`)
}

func (f *fakeHFDevice) serveStatus(w http.ResponseWriter, status int, okBody string) {
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"detail":"fake failure"}`))
		return
	}
	_, _ = w.Write([]byte(okBody))
}

func (f *fakeHFDevice) serveChat(w http.ResponseWriter, r *http.Request, body string) {
	if r.Header.Get("Authorization") != "Bearer owui-session" || f.rejectFirst > 0 {
		f.rejectFirst--
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Not authenticated"}`))
		return
	}
	if f.chatStatus != 0 {
		w.WriteHeader(f.chatStatus)
		_, _ = w.Write([]byte(f.chatBody))
		return
	}
	if strings.Contains(body, `"stream":true`) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"HFOK\"}}]}\n\n" +
			"data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		return
	}
	_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","model":"` + hfTestModel +
		`","choices":[{"index":0,"message":{"role":"assistant","content":"HFOK"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
}

// seen returns the requests made to path.
func (f *fakeHFDevice) seen(path string) []fakeHFRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeHFRequest
	for _, req := range f.requests {
		if req.path == path {
			out = append(out, req)
		}
	}
	return out
}

// deviceTokenLeak names the first OpenWebUI request (sign-in or Ollama) that
// carried the device token; the native device paths may carry it.
func (f *fakeHFDevice) deviceTokenLeak() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, req := range f.requests {
		if !strings.HasPrefix(req.path, "/ollama/") && !strings.HasPrefix(req.path, "/api/v1/auths/") {
			continue
		}
		if strings.Contains(req.auth, testDeviceToken) {
			return req.path
		}
	}
	return ""
}

// newFakeHFBridge starts fake on loopback and builds a bridge whose device
// and OpenWebUI backend it is. host is the loopback IP the fake listens on
// when not empty; any other than 127.0.0.1 makes the bridge probe and start
// OpenWebUI, which it skips for a 127.0.0.1 device. It must be an IP
// literal: a name such as "localhost" needs /etc/hosts, which some test
// containers lack, and then becomes a DNS query the network guard refuses.
func newFakeHFBridge(t *testing.T, fake *fakeHFDevice, host string, cfg Config) *Bridge {
	t.Helper()
	server := startFakeHFServer(t, fake, host)
	base, _ := url.Parse(server.URL)
	cfg.DeviceIP = base.Host
	cfg.OllamaPort = base.Port()
	if cfg.OpenWebUIEmail == "" {
		cfg.OpenWebUIEmail = "owui-test@example.invalid"
		cfg.OpenWebUIPassword = fakeHFSignInSecret
	}
	resetModelsCache(t)
	bridge := newRouteTestBridge(t, cfg)
	bridge.auth.Set(testDeviceToken)
	return bridge
}

// startFakeHFServer serves fake on host (127.0.0.1 when empty).
func startFakeHFServer(t *testing.T, fake *fakeHFDevice, host string) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(fake)
	if host != "" {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			t.Skipf("cannot listen on loopback %s: %v", host, err)
		}
		_ = server.Listener.Close()
		server.Listener = listener
	}
	server.Start()
	t.Cleanup(server.Close)
	return server
}

// resetModelsCache empties the process-wide /v1/models cache now and after
// the test: its key does not tell two test bridges apart.
func resetModelsCache(t *testing.T) {
	reset := func() {
		modelsCacheMu.Lock()
		modelsCacheUntil = time.Time{}
		modelsCacheMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// hfChatBody is an OpenAI chat request for the hf.co test model.
func hfChatBody(stream bool) string {
	if stream {
		return `{"model":"` + hfTestModel + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	}
	return `{"model":"` + hfTestModel + `","messages":[{"role":"user","content":"hi"}]}`
}

func serveBridge(bridge *Bridge, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	bridge.ServeHTTP(rec, req)
	return rec
}

func assertErrorMentions(t *testing.T, rec *httptest.ResponseRecorder, words ...string) {
	t.Helper()
	for _, word := range words {
		if !strings.Contains(rec.Body.String(), word) {
			t.Fatalf("reply does not mention %q: %s", word, rec.Body.String())
		}
	}
}

// pathsAfter lists the request paths made after the first request to path.
func (f *fakeHFDevice) pathsAfter(path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	found := false
	for _, req := range f.requests {
		if found {
			out = append(out, req.path)
		}
		found = found || req.path == path
	}
	return out
}

// serveOllamaNative answers Ollama's own /api/chat and /api/generate.
func (f *fakeHFDevice) serveOllamaNative(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer owui-session" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Not authenticated"}`))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	_, _ = w.Write([]byte(`{"model":"` + hfTestModel + `","message":{"role":"assistant","content":"HFOK"},"response":"HFOK","done":true}` + "\n"))
}
