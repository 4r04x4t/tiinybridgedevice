package main

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// streamingOllamaPull is a fake OpenWebUI whose /ollama/api/pull writes one
// progress line, flushes it, and then holds the stream open until release is
// closed, like Ollama during a long download.
func streamingOllamaPull(release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auths/signin":
			_, _ = w.Write([]byte(`{"token":"owui-session"}`))
		case "/ollama/api/pull":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`{"status":"pulling manifest"}` + "\n"))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			_, _ = w.Write([]byte(`{"status":"success"}` + "\n"))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
}

// The pull route documents a progress stream: the first line must reach the
// client while Ollama is still working, not when the pull ends.
func TestRouterHFOllamaPullStreamsProgressLines(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(streamingOllamaPull(release))
	base, _ := url.Parse(upstream.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:          base.Host,
		OllamaPort:        base.Port(),
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "placeholder-password",
	})
	front := httptest.NewServer(bridge)
	lines := make(chan string, 2)
	// Unblock the upstream first: front.Close waits for the handler, which
	// is still copying the held-open stream.
	defer func() {
		close(release)
		front.CloseClientConnections()
		upstream.CloseClientConnections()
		front.Close()
		upstream.Close()
		for range lines {
		}
	}()

	go func() {
		defer close(lines)
		body := `{"model":"hf.co/o/m:Q4_K_M","skip_preflight":true}`
		resp, err := http.Post(front.URL+"/router/hf/ollama/pull", "application/json", strings.NewReader(body))
		if err != nil {
			return
		}
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()

	select {
	case line := <-lines:
		if !strings.Contains(line, "pulling manifest") {
			t.Fatalf("first line = %q, want the pulling manifest progress line", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no progress line reached the client while the pull was still running")
	}
}
