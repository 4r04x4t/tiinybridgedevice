package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// chatHeaderUpstream answers chat calls with the given status; any other
// path reports that no model is running.
func chatHeaderUpstream(t *testing.T, status int) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/chat/completions" {
			_, _ = w.Write([]byte(`{"running":[]}`))
			return
		}
		w.WriteHeader(status)
		if status >= http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"error":{"message":"upstream said no"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func chatHeaderRequest(bridge *Bridge, model string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`)))
	return rec
}

func assertNoRoutingHeaders(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body.String(), wantStatus)
	}
	for _, header := range []string{"X-Tiiny-Served-By", "X-Tiiny-Degraded"} {
		if got := rec.Header().Get(header); got != "" {
			t.Errorf("error reply %d carries %s: %q; no model served this request", rec.Code, header, got)
		}
	}
}

func TestChatErrorRepliesCarryNoRoutingHeaders(t *testing.T) {
	cases := []struct {
		name          string
		upstream      int
		model         string
		fallbackChain string
		openCircuit   bool
		wantStatus    int
	}{
		{name: "circuit open", upstream: http.StatusOK, model: "large", openCircuit: true, wantStatus: http.StatusServiceUnavailable},
		{name: "circuit of the fallback open too", upstream: http.StatusOK, model: "large", fallbackChain: "large>small",
			openCircuit: true, wantStatus: http.StatusServiceUnavailable},
		{name: "relayed upstream 400", upstream: http.StatusBadRequest, model: "large", wantStatus: http.StatusBadRequest},
		{name: "relayed upstream 500", upstream: http.StatusInternalServerError, model: "large", wantStatus: http.StatusInternalServerError},
		{name: "relayed upstream 400 after smart routing", upstream: http.StatusBadRequest, model: "tiiny-auto", wantStatus: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := chatHeaderUpstream(t, tc.upstream)
			bridge := newRouteTestBridge(t, Config{
				OpenAIUpstream: upstream.URL + "/v1",
				DefaultModel:   "large",
				FallbackChain:  tc.fallbackChain,
				OfflineMode:    true,
				Timeout:        time.Second,
			})
			if tc.openCircuit {
				openTestCircuit(bridge.circuits, upstream.URL+"/v1/chat/completions")
			}

			assertNoRoutingHeaders(t, chatHeaderRequest(bridge, tc.model), tc.wantStatus)
		})
	}
}

func TestChatModelReplyStillNamesItsModel(t *testing.T) {
	upstream := chatHeaderUpstream(t, http.StatusOK)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", OfflineMode: true, Timeout: time.Second})

	rec := chatHeaderRequest(bridge, "large")

	if rec.Code != http.StatusOK || rec.Header().Get("X-Tiiny-Served-By") != "local:large" || rec.Header().Get("X-Tiiny-Degraded") != "" {
		t.Fatalf("status=%d headers=%v", rec.Code, rec.Header())
	}
}

func TestCloudErrorReplyCarriesNoServedByHeader(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`))
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:            "admin-token",
		ClientTokens:           "claude=claude-token:cloud=true",
		CloudAnthropicUpstream: cloud.URL,
		CloudAnthropicAPIKey:   "upstream-test-key",
	})
	setTestRouteMode(t, bridge, "claude", routeModeCloud)

	rec := authTestRequest(bridge, http.MethodPost, "/anthropic/v1/messages",
		`{"model":"claude","messages":[]}`, "claude-token", lanTestRemoteAddr)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("cloud error = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Tiiny-Served-By"); got != "" {
		t.Fatalf("cloud error reply carries X-Tiiny-Served-By %q", got)
	}
}
