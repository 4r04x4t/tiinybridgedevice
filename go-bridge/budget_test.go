package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRouterBudgetWithFiveConcurrentStreams(t *testing.T) {
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("fake stream does not support flushing")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 128; i++ {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"budget\"}}]}\n\n")
		}
		flusher.Flush()
		started <- struct{}{}
		<-release
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: upstream.URL + "/v1",
		Timeout:        5 * time.Second,
	})
	bridge.npuSem = make(chan struct{}, 5)
	runtime.GC()
	idleRSS := readTestProcessRSSKB(t)
	idleGoroutines := runtime.NumGoroutine()

	recorders := make([]*httptest.ResponseRecorder, 5)
	var workers sync.WaitGroup
	for i := range recorders {
		recorders[i] = httptest.NewRecorder()
		request := httptest.NewRequest(
			http.MethodPost,
			"/v1/chat/completions",
			strings.NewReader(`{"model":"budget-model","stream":true}`),
		)
		workers.Add(1)
		go func(index int, req *http.Request) {
			defer workers.Done()
			bridge.ServeHTTP(recorders[index], req)
		}(i, request)
	}
	for i := 0; i < len(recorders); i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("five streaming requests did not become active")
		}
	}
	runtime.GC()
	loadRSS := readTestProcessRSSKB(t)
	loadGoroutines := runtime.NumGoroutine()

	close(release)
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("streaming requests did not finish")
	}
	for i, recorder := range recorders {
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "[DONE]") {
			t.Fatalf("stream %d = %d %q", i, recorder.Code, recorder.Body.String())
		}
	}
	if transport, ok := bridge.httpClient.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
	runtime.GC()
	deadline := time.Now().Add(time.Second)
	postGoroutines := runtime.NumGoroutine()
	for postGoroutines > idleGoroutines+8 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		runtime.GC()
		postGoroutines = runtime.NumGoroutine()
	}
	t.Logf("budget idle_rss_kb=%d load_rss_kb=%d idle_goroutines=%d load_goroutines=%d post_goroutines=%d",
		idleRSS, loadRSS, idleGoroutines, loadGoroutines, postGoroutines)
	if idleRSS == 0 || loadRSS == 0 {
		t.Fatal("RSS measurement was not available")
	}
	if postGoroutines > idleGoroutines+8 {
		t.Fatalf("goroutines after stream load = %d, idle = %d", postGoroutines, idleGoroutines)
	}
}

func TestProxyStreamLongLineUsesBoundedReader(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	longLine := strings.Repeat("x", maxProxyStreamLineBytes+128) + "\n"
	usage := "data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1}}\n\n"
	body := longLine + usage + "data: [DONE]\n\n"
	response := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/stream", nil)

	bridge.writeProxyStreamResponse(recorder, request, response, "text/event-stream", time.Now())

	if recorder.Body.String() != body {
		t.Fatalf("long stream changed: got %d bytes, want %d", recorder.Body.Len(), len(body))
	}
}

func TestEphemeralTokenStoreIsBounded(t *testing.T) {
	ephemeralMu.Lock()
	previous := ephemeralTokens
	ephemeralTokens = make(map[string]ephemeralTokenEntry)
	ephemeralMu.Unlock()
	t.Cleanup(func() {
		ephemeralMu.Lock()
		ephemeralTokens = previous
		ephemeralMu.Unlock()
	})

	lastToken := ""
	for i := 0; i < maxEphemeralTokens+32; i++ {
		token, _, err := issueEphemeralToken(fmt.Sprintf("token-%d", i), time.Hour, false)
		if err != nil {
			t.Fatal(err)
		}
		lastToken = token
	}
	ephemeralMu.Lock()
	count := len(ephemeralTokens)
	ephemeralMu.Unlock()
	if count > maxEphemeralTokens {
		t.Fatalf("ephemeral token count = %d", count)
	}
	entry, ok := matchEphemeralToken(lastToken)
	if !ok || entry.Name != fmt.Sprintf("token-%d", maxEphemeralTokens+31) {
		t.Fatalf("newest ephemeral token missing: %#v, %v", entry, ok)
	}
}

func readTestProcessRSSKB(t *testing.T) int64 {
	t.Helper()
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Skipf("RSS measurement unavailable: %v", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	t.Fatal("VmRSS not found in /proc/self/status")
	return 0
}
