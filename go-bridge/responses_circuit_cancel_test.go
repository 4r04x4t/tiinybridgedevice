package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Responses translation path has its own upstream call; client aborts
// there must not open the circuit either.
func TestResponsesClientAbortsDoNotOpenTheCircuit(t *testing.T) {
	arrived := make(chan struct{}, circuitFailureThreshold+1)
	hang := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-hang:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer upstream.Close()
	var releaseOnce sync.Once
	releaseHang := func() { releaseOnce.Do(func() { close(hang) }) }
	defer releaseHang()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: upstream.URL + "/v1", ResponsesMode: "translate", DefaultModel: "local", Timeout: 5 * time.Second,
	})
	const body = `{"model":"local","input":"hi"}`

	for index := 0; index < circuitFailureThreshold+1; index++ {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)).WithContext(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			bridge.ServeHTTP(httptest.NewRecorder(), req)
		}()
		select {
		case <-arrived:
		case <-done:
			t.Fatalf("request %d never reached the upstream: the circuit is already open", index+1)
		}
		cancel()
		<-done
	}

	releaseHang()
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("request after %d client aborts = %d %s, want 200", circuitFailureThreshold+1, rec.Code, rec.Body.String())
	}
}
