package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// cutReplyUpstream sends chunk as the start of a chunked reply and then drops
// the connection, as the device does when it reboots or its USB link goes away.
func cutReplyUpstream(t *testing.T, contentType, chunk string) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
			contentType, len(chunk), chunk)
		_ = rw.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// assertCutReply posts to the server and expects everything that arrived
// before the cut, followed by a read error instead of a clean end of body.
func assertCutReply(t *testing.T, server *httptest.Server, path, body, chunk string) {
	t.Helper()
	resp, err := server.Client().Post(server.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.ProtoAtLeast(2, 0) != server.EnableHTTP2 {
		t.Errorf("the reply came over %s, but HTTP/2 enabled = %v", resp.Proto, server.EnableHTTP2)
	}
	got, readErr := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(got) != chunk {
		t.Errorf("status = %d with %d body bytes, want 200 with the %d bytes sent before the cut", resp.StatusCode, len(got), len(chunk))
	}
	if readErr == nil {
		t.Errorf("a reply cut by the upstream reached the client as a complete one")
	}
}

// The 200 is already sent when the upstream goes away, so an aborted
// connection is the only way to tell the client that the body is incomplete.
func TestProxyReplyCutByTheUpstreamIsNotComplete(t *testing.T) {
	const chatChunk = `data: {"choices":[{"delta":{"content":"Half an ans"}}]}` + "\n\n"
	cases := []struct {
		name, path, body, contentType, chunk string
		http2                                bool
	}{
		{name: "audio", path: "/v1/audio/speech", body: `{"input":"hi"}`,
			contentType: "audio/mpeg", chunk: strings.Repeat("x", 4096)},
		{name: "chat stream", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"messages":[]}`,
			contentType: "text/event-stream", chunk: chatChunk},
		{name: "chat stream over HTTP/2", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"messages":[]}`,
			contentType: "text/event-stream", chunk: chatChunk, http2: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := cutReplyUpstream(t, tc.contentType, tc.chunk)
			front := httptest.NewUnstartedServer(newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"}))
			defer front.Close()
			if tc.http2 {
				front.EnableHTTP2 = true
				front.StartTLS()
			} else {
				front.Start()
			}
			assertCutReply(t, front, tc.path, tc.body, tc.chunk)
		})
	}
}

// The other relays of a long upstream reply share the same rule.
func TestRelayedStreamCutByTheUpstreamIsNotComplete(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	relays := map[string]func(w http.ResponseWriter, r *http.Request, resp *http.Response){
		"cloud stream": func(w http.ResponseWriter, r *http.Request, resp *http.Response) {
			bridge.copyCloudStream(w, r, resp.Body, time.Now())
		},
		"OpenWebUI pull": func(w http.ResponseWriter, _ *http.Request, resp *http.Response) { writeOpenWebUIResponse(w, resp) },
		"native import":  func(w http.ResponseWriter, _ *http.Request, resp *http.Response) { relayTiinyImportStream(w, resp) },
	}
	const chunk = `{"status":"pulling"}` + "\n"
	for name, relay := range relays {
		t.Run(name, func(t *testing.T) {
			upstream := cutReplyUpstream(t, "application/x-ndjson", chunk)
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				resp, err := http.Get(upstream.URL)
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				relay(w, r, resp)
			}))
			defer front.Close()
			assertCutReply(t, front, "/", "{}", chunk)
		})
	}
}
