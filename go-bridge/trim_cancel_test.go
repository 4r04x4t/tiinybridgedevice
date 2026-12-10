package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// longHistoryChat is a chat whose history is far over the 48,000-character
// context budget of guardrailTestBridge, so the trim has work to do.
func longHistoryChat() string {
	turn := `{"role":"user","content":"` + strings.Repeat("x", 500) + `"},`
	return `{"model":"test-model","messages":[{"role":"system","content":"be brief"},` +
		strings.Repeat(turn, 200) + `{"role":"user","content":"last"}]}`
}

// A client that has gone away while its request waited for the slot gets no
// context trim and no re-encoded request: the pipeline stops there.
func TestProxyStopsPreparingWhenTheClientIsGone(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	marshals := countProxyRequestMarshals(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(longHistoryChat())).WithContext(ctx)
	pipeline := newProxyPipeline(req, server.URL+"/v1/chat/completions", "", false)

	if bridge.prepareProxyPipeline(httptest.NewRecorder(), req, pipeline) {
		t.Fatal("prepareProxyPipeline went on for a client that is gone")
	}
	if *marshals != 0 {
		t.Fatalf("the request was re-encoded %d times for a client that is gone, want 0", *marshals)
	}
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
}

// The same request from a client that is still there is trimmed and sent.
func TestProxyStillTrimsForAConnectedClient(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)

	rec := postJSONValuesRoute(bridge, "/v1/chat/completions", longHistoryChat())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if sent := upstream.last(t); len(sent) > 50000 || !strings.Contains(string(sent), `"last"`) {
		t.Fatalf("the upstream got %d bytes; want the trimmed history with the last turn", len(sent))
	}
}

func TestContextTrimLeavesTheMessagesOnceTheContextIsDone(t *testing.T) {
	var reqMap map[string]any
	if err := json.Unmarshal([]byte(longHistoryChat()), &reqMap); err != nil {
		t.Fatal(err)
	}
	before := len(reqMap["messages"].([]any))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if trimContextMessagesContext(ctx, reqMap, 48000) {
		t.Fatal("the trim reported a change for a context that is done")
	}
	if after := len(reqMap["messages"].([]any)); after != before {
		t.Fatalf("the trim dropped messages for a context that is done: %d -> %d", before, after)
	}
	if !trimContextMessagesContext(context.Background(), reqMap, 48000) {
		t.Fatal("the trim did nothing for a live context")
	}
	if after := len(reqMap["messages"].([]any)); after >= before {
		t.Fatalf("the trim kept %d of %d messages", after, before)
	}
}

// A client that is gone while its request is prepared is still recorded as a
// disconnect, like one that goes away while the upstream call runs.
func TestProxyRecordsADisconnectWhilePreparing(t *testing.T) {
	upstream, server := newBodyLimitUpstream(t)
	bridge := guardrailTestBridge(t, server.URL, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(longHistoryChat())).WithContext(ctx)
	pipeline := newProxyPipeline(req, server.URL+"/v1/chat/completions", "", false)
	before := disconnectStatsSnapshot()["client_canceled"]

	bridge.runProxyPipeline(httptest.NewRecorder(), req, pipeline, time.Now())
	if got := disconnectStatsSnapshot()["client_canceled"]; got <= before {
		t.Fatalf("client_canceled disconnects = %d after the run, want more than %d", got, before)
	}
	if n := upstream.count(); n != 0 {
		t.Fatalf("the upstream received %d requests, want 0", n)
	}
}
