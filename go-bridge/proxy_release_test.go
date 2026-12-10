package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// proxyReleaseState is what the pipeline still holds when it starts to read
// the upstream reply.
type proxyReleaseState struct {
	seen             bool
	rawRequest       bool
	inferenceRequest bool
	upstreamBody     bool
}

func watchProxyRelease(t *testing.T) *proxyReleaseState {
	t.Helper()
	state := &proxyReleaseState{}
	previous := proxyReplyReadHook
	proxyReplyReadHook = func(pipeline *proxyPipeline) {
		state.seen = true
		state.rawRequest = pipeline.rawRequest != nil
		state.inferenceRequest = pipeline.inferenceRequest != nil
		state.upstreamBody = bufferedUpstreamBodyHeld(pipeline.response.Request)
	}
	t.Cleanup(func() { proxyReplyReadHook = previous })
	return state
}

// Through ServeHTTP: the request copies of a plain chat request, and the
// buffered upstream body, are gone before the reply is read.
func TestProxyReleasesTheRequestBeforeReadingTheReply(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	state := watchProxyRelease(t)
	body := `{"model":"test-model","max_tokens":64,"messages":[{"role":"user","content":"` +
		strings.Repeat("x", 4096) + `"}]}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK || string(upstream.last(t)) != body {
		t.Fatalf("status = %d, reply = %s", rec.Code, rec.Body.String())
	}
	if !state.seen {
		t.Fatal("the pipeline never reached the reply")
	}
	if state.rawRequest || state.inferenceRequest || state.upstreamBody {
		t.Fatalf("still held while the reply is read: %+v", *state)
	}
}

// A request with tools keeps only its decoded form, for a repair call.
func TestProxyKeepsOnlyTheDecodedToolRequestForTheReply(t *testing.T) {
	_, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	state := watchProxyRelease(t)
	body := `{"model":"test-model","max_tokens":64,"tools":[{"type":"function","function":{"name":"f","parameters":{}}}],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK || !state.seen {
		t.Fatalf("status = %d, reply = %s", rec.Code, rec.Body.String())
	}
	if state.rawRequest || !state.inferenceRequest || state.upstreamBody {
		t.Fatalf("held while the reply is read: %+v", *state)
	}
}
