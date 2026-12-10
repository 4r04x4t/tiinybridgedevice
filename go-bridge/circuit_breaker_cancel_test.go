package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A client that walks away says nothing about the upstream's health, so its
// aborted requests must not open the circuit for everybody else.
func TestClientAbortsDoNotOpenTheCircuit(t *testing.T) {
	arrived := make(chan struct{}, circuitFailureThreshold+1)
	hang := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice the aborted connection
		select {
		case <-hang:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer upstream.Close()
	var releaseOnce sync.Once
	releaseHang := func() { releaseOnce.Do(func() { close(hang) }) }
	defer releaseHang()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", Timeout: 5 * time.Second})
	const body = `{"model":"local","messages":[{"role":"user","content":"hi"}]}`

	for index := 0; index < circuitFailureThreshold+1; index++ {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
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
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("request after %d client aborts = %d %s, want 200", circuitFailureThreshold+1, rec.Code, rec.Body.String())
	}
	for key, state := range bridge.circuits.Snapshot() {
		if state.Failures != 0 || state.State != "closed" {
			t.Fatalf("circuit %s = %+v after client aborts", key, state)
		}
	}
}

func TestRecordErrorIgnoresClientCancellationAndDeadline(t *testing.T) {
	const target = "http://device.test:11435/v1/chat/completions"
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, release := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer release()
	upstreamErr := errors.New("connection refused")

	circuits := NewCircuitBreakers()
	for index := 0; index < circuitFailureThreshold; index++ {
		circuits.RecordError(cancelled, target, context.Canceled)
		circuits.RecordError(expired, target, context.DeadlineExceeded)
	}
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("client-side cancellations opened the circuit")
	}
	for index := 0; index < circuitFailureThreshold; index++ {
		circuits.RecordError(context.Background(), target, upstreamErr)
	}
	if allowed, _ := circuits.Allow(target); allowed {
		t.Fatal("real upstream errors did not open the circuit")
	}
}

func openTestCircuit(circuits *CircuitBreakers, target string) {
	for index := 0; index < circuitFailureThreshold; index++ {
		circuits.Record(target, false)
	}
}

// The single half-open probe must not be lost when its holder never reports
// a result: after a timeout the next caller gets to probe.
func TestHalfOpenProbeIsReleasedAfterTimeout(t *testing.T) {
	const target = "http://device.test:11435/v1/chat/completions"
	circuits := NewCircuitBreakers()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	circuits.now = func() time.Time { return now }
	openTestCircuit(circuits, target)
	now = now.Add(circuitOpenDuration + time.Second)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("first half-open probe rejected")
	}
	now = now.Add(circuitProbeTimeout - time.Second)
	if allowed, _ := circuits.Allow(target); allowed {
		t.Fatal("second probe allowed while the first is still within its timeout")
	}
	now = now.Add(2 * time.Second)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("half-open probe was never released: the circuit is stuck")
	}
}

func TestCancelledHalfOpenProbeIsReleasedAtOnce(t *testing.T) {
	const target = "http://device.test:11435/v1/chat/completions"
	circuits := NewCircuitBreakers()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	circuits.now = func() time.Time { return now }
	openTestCircuit(circuits, target)
	now = now.Add(circuitOpenDuration + time.Second)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("first half-open probe rejected")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	circuits.RecordError(cancelled, target, context.Canceled)
	if allowed, _ := circuits.Allow(target); !allowed {
		t.Fatal("probe slot not released after its holder's client went away")
	}
}
