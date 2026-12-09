package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoSafeRestartsPanickedLoop(t *testing.T) {
	originalSleep := supervisorSleep
	supervisorSleep = func(time.Duration) {}
	t.Cleanup(func() { supervisorSleep = originalSleep })

	var calls atomic.Int32
	finished := make(chan struct{})
	bridge := &Bridge{}
	bridge.goSafe("test-loop", func() {
		if calls.Add(1) == 1 {
			panic("first attempt")
		}
		close(finished)
	}, GoSafeOptions{Restart: true})

	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("supervised loop did not restart")
	}
	if calls.Load() != 2 {
		t.Fatalf("supervised loop calls = %d", calls.Load())
	}
	if supervisorPanicSnapshot()["test-loop"] == 0 {
		t.Fatal("panic counter was not incremented")
	}
}

func TestGoSafeMarksShortJobPanic(t *testing.T) {
	var notified atomic.Int32
	bridge := &Bridge{}
	bridge.goSafe("test-job", func() {
		panic("job failure")
	}, GoSafeOptions{OnPanic: func(any) {
		notified.Add(1)
	}})
	deadline := time.Now().Add(time.Second)
	for notified.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if notified.Load() != 1 {
		t.Fatal("short-job panic callback was not called")
	}
}

func TestHTTPPanicReturnsNormalizedError(t *testing.T) {
	bridge := &Bridge{}
	request := httptest.NewRequest(http.MethodGet, "/stats", nil)
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d %s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	errorPayload, ok := payload["error"].(map[string]any)
	if !ok || errorPayload["code"] != "panic_recovered" {
		t.Fatalf("panic body = %s", recorder.Body.String())
	}
}
