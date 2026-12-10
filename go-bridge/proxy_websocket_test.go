package main

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type seenUpstreamRequest struct {
	Method, Path, Host, Authorization, APIKey string
	Body                                      map[string]any
}

func recordUpstreamRequest(r *http.Request) seenUpstreamRequest {
	seen := seenUpstreamRequest{
		Method:        r.Method,
		Path:          r.URL.Path,
		Host:          r.Host,
		Authorization: r.Header.Get("Authorization"),
		APIKey:        r.Header.Get("x-api-key"),
	}
	_ = json.NewDecoder(r.Body).Decode(&seen.Body)
	return seen
}

// A POST that merely carries WebSocket upgrade headers is an ordinary
// inference request: it must get the guardrails and the device token.
func TestPostWithUpgradeHeadersUsesTheNormalPipeline(t *testing.T) {
	seen := make(chan seenUpstreamRequest, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- recordUpstreamRequest(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream:  upstream.URL + "/v1",
		BridgeToken:     "bridge-admin-placeholder",
		TiinyAPIKey:     "device-token-placeholder",
		MaxOutputTokens: 64,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"local","max_tokens":9999,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer bridge-admin-placeholder")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	got := <-seen
	if got.Authorization != "Bearer device-token-placeholder" {
		t.Fatalf("upstream Authorization = %q, want the bridge's device token", got.Authorization)
	}
	if limit, _ := got.Body["max_tokens"].(float64); limit != 64 {
		t.Fatalf("upstream max_tokens = %v, want the 64 guardrail", got.Body["max_tokens"])
	}
}

func upgradeEchoUpstream(t *testing.T, seen chan<- seenUpstreamRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- recordUpstreamRequest(r)
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString("pong:" + strings.TrimSpace(line) + "\n")
		_ = rw.Flush()
	}))
}

// A real GET upgrade is tunnelled to the rewritten upstream path with the
// bridge's device token; the caller's bridge credentials stay on the bridge.
func TestGetUpgradeUsesRewrittenPathAndDeviceToken(t *testing.T) {
	seen := make(chan seenUpstreamRequest, 1)
	upstream := upgradeEchoUpstream(t, seen)
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{
		OllamaUp:    upstream.URL,
		BridgeToken: "bridge-admin-placeholder",
		TiinyAPIKey: "device-token-placeholder",
	})
	front := httptest.NewServer(bridge)
	defer front.Close()

	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(front.URL, "http://"), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = conn.Write([]byte("GET /ollama/api/ws?room=1 HTTP/1.1\r\nHost: bridge.test\r\n" +
		"Authorization: Bearer bridge-admin-placeholder\r\nx-api-key: bridge-admin-placeholder\r\n" +
		"Connection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("status line = %q err=%v", status, err)
	}
	for {
		header, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(header) == "" {
			break
		}
	}
	_, _ = conn.Write([]byte("ping\n"))
	if echo, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(echo) != "pong:ping" {
		t.Fatalf("tunnel reply = %q err=%v", echo, err)
	}
	got := <-seen
	if got.Path != "/api/ws" {
		t.Fatalf("upstream path = %q, want the rewritten /api/ws", got.Path)
	}
	if got.Authorization != "Bearer device-token-placeholder" || got.APIKey != "" {
		t.Fatalf("upstream credentials = %q / %q, want only the device token", got.Authorization, got.APIKey)
	}
}
