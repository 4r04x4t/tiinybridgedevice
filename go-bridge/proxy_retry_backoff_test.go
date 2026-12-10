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

// A client that hangs up while the bridge waits to retry a 529 must leave a
// recorded 503 and a disconnect entry behind, not an empty 200.
func TestClientGoneDuringProxyBackoffWritesNormalized503(t *testing.T) {
	arrived := make(chan struct{}, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(529)
		_, _ = w.Write([]byte(`{"error":"model loading"}`))
		arrived <- struct{}{}
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})
	before := disconnectStatsSnapshot()["client_canceled"]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"local","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridge.ServeHTTP(rec, req)
	}()
	<-arrived
	time.Sleep(300 * time.Millisecond) // let the handler enter the back-off wait
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler kept waiting after the client went away")
	}

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d (body %q), want 503", rec.Code, rec.Body.String())
	}
	var payload struct {
		Error struct {
			Message, Type, Code string
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Error.Message == "" || payload.Error.Code != "request_cancelled" {
		t.Fatalf("body = %s (err %v), want the OpenAI error shape with code request_cancelled", rec.Body.String(), err)
	}
	if after := disconnectStatsSnapshot()["client_canceled"]; after < before+1 {
		t.Fatalf("client_canceled disconnects = %d, want at least %d", after, before+1)
	}
}
