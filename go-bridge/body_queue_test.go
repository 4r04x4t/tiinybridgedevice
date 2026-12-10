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

// readRecorder is a request body that records when it is first read.
type readRecorder struct {
	body io.Reader
	once sync.Once
	read chan struct{}
}

func newReadRecorder(body string) *readRecorder {
	return &readRecorder{body: strings.NewReader(body), read: make(chan struct{})}
}

func (rr *readRecorder) Read(p []byte) (int, error) {
	rr.once.Do(func() { close(rr.read) })
	return rr.body.Read(p)
}

func (rr *readRecorder) wasRead() bool {
	select {
	case <-rr.read:
		return true
	default:
		return false
	}
}

// blockingChatUpstream answers chat completions only after release is closed;
// entered receives one value per request that reached it.
func blockingChatUpstream(t *testing.T) (server *httptest.Server, entered chan struct{}, release chan struct{}) {
	t.Helper()
	entered = make(chan struct{}, 8)
	release = make(chan struct{})
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(server.Close)
	return server, entered, release
}

func waitForSignal(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// queuedBodyCase runs a first request that holds the inference slot at a
// blocked upstream, then a second one whose body records when it is read.
// It reports whether the second body was read while the first still ran.
func queuedBodyCase(t *testing.T, path, first, second string) bool {
	t.Helper()
	server, entered, release := blockingChatUpstream(t)
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: server.URL + "/v1",
		AnthropicUp:    server.URL,
		ResponsesMode:  "translate",
		MaxBodyBytes:   4096,
		OfflineMode:    true,
	})
	var done sync.WaitGroup
	serve := func(req *http.Request) {
		defer done.Done()
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	done.Add(2)
	go serve(httptest.NewRequest(http.MethodPost, path, strings.NewReader(first)))
	waitForSignal(t, "the first request at the upstream", entered)

	recorder := newReadRecorder(second)
	req := httptest.NewRequest(http.MethodPost, path, recorder)
	req.ContentLength = int64(len(second))
	go serve(req)
	time.Sleep(400 * time.Millisecond)
	readEarly := recorder.wasRead()

	close(release)
	done.Wait()
	if !recorder.wasRead() {
		t.Fatal("the second body was never read")
	}
	return readEarly
}

func paddedText(n int) string { return strings.Repeat("x", n) }

func TestResponsesBodyIsNotReadWhileTheSlotIsBusy(t *testing.T) {
	body := `{"model":"test-model","input":"` + paddedText(2500) + `"}`
	if queuedBodyCase(t, "/v1/responses", body, body) {
		t.Fatal("a queued /v1/responses body was read while another request held the inference slot")
	}
}

func TestLargeAnthropicBodyIsNotReadWhileTheBudgetIsTaken(t *testing.T) {
	body := `{"model":"test-model","max_tokens":10,"messages":[{"role":"user","content":"` + paddedText(2500) + `"}]}`
	if queuedBodyCase(t, "/anthropic/v1/messages", body, body) {
		t.Fatal("a queued /v1/messages body was read although the in-flight body budget was used up")
	}
}

func TestSmallAnthropicBodiesAreStillReadConcurrently(t *testing.T) {
	body := `{"model":"test-model","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	if !queuedBodyCase(t, "/anthropic/v1/messages", body, body) {
		t.Fatal("a small /v1/messages body waited although the body budget had room")
	}
}

func TestBodyBudgetIsFirstInFirstOutAndCancellable(t *testing.T) {
	budget := newBodyBudget(10)
	releaseA, ok := budget.acquire(context.Background(), 8)
	if !ok {
		t.Fatal("first acquire failed")
	}
	got := make(chan string, 2)
	go func() {
		release, ok := budget.acquire(context.Background(), 6)
		if ok {
			got <- "big"
			release()
		}
	}()
	waitFor(t, "the big waiter to queue", func() bool { return budget.waiting() == 1 })
	go func() {
		release, ok := budget.acquire(context.Background(), 5)
		if ok {
			got <- "small"
			release()
		}
	}()
	waitFor(t, "the small waiter to queue", func() bool { return budget.waiting() == 2 })
	releaseA()
	if first := <-got; first != "big" {
		t.Fatalf("first grant went to %q, want the earlier big waiter", first)
	}
	<-got

	hold, _ := budget.acquire(context.Background(), 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := budget.acquire(ctx, 5); ok {
		t.Fatal("a cancelled waiter must not get the budget")
	}
	hold()
	if budget.waiting() != 0 || budget.inUse() != 0 {
		t.Fatalf("budget not empty after all releases: waiting=%d used=%d", budget.waiting(), budget.inUse())
	}
}
