package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordTelegramWaits replaces the retry sleep, so the tests see the waits
// the bot asked for without spending them.
func recordTelegramWaits(t *testing.T) *[]time.Duration {
	t.Helper()
	var mu sync.Mutex
	waits := &[]time.Duration{}
	previous := tgWait
	tgWait = func(ctx context.Context, d time.Duration) bool {
		mu.Lock()
		*waits = append(*waits, d)
		mu.Unlock()
		return ctx.Err() == nil
	}
	t.Cleanup(func() { tgWait = previous })
	return waits
}

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) lines(containing string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var matched []string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.Contains(line, containing) {
			matched = append(matched, line)
		}
	}
	return matched
}

func captureLog(t *testing.T) *lockedLog {
	t.Helper()
	captured := &lockedLog{}
	previous := log.Writer()
	log.SetOutput(captured)
	t.Cleanup(func() { log.SetOutput(previous) })
	return captured
}

func telegramStatusResponse(req *http.Request, status int, body string) *http.Response {
	resp := telegramHTTPResponse(req, body)
	resp.StatusCode = status
	return resp
}

// tgSendFake answers sendMessage calls from a script of statuses (200 once
// the script is used up) and records the texts that were accepted.
type tgSendFake struct {
	mu        sync.Mutex
	script    []int
	retry     int
	attempts  int
	delivered []string
}

func (f *tgSendFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Text string `json:"text"`
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		defer f.mu.Unlock()
		status := http.StatusOK
		if f.attempts < len(f.script) {
			status = f.script[f.attempts]
		}
		f.attempts++
		switch status {
		case http.StatusOK:
			f.delivered = append(f.delivered, body.Text)
			return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
		case http.StatusTooManyRequests:
			return telegramStatusResponse(req, status, fmt.Sprintf(
				`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after %d","parameters":{"retry_after":%d}}`, f.retry, f.retry)), nil
		default:
			return telegramStatusResponse(req, status, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`), nil
		}
	})}
}

func newTelegramSendBridge(t *testing.T) *Bridge {
	t.Helper()
	return newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "7"})
}

func TestTelegramSendHonoursRetryAfter(t *testing.T) {
	waits := recordTelegramWaits(t)
	fake := &tgSendFake{script: []int{http.StatusTooManyRequests}, retry: 2}
	bridge := newTelegramSendBridge(t)

	bridge.tgSendMessage(context.Background(), fake.client(), 7, "hello")

	if len(fake.delivered) != 1 || fake.delivered[0] != "hello" || fake.attempts != 2 {
		t.Fatalf("after one 429: delivered=%q attempts=%d, want the message on the second attempt", fake.delivered, fake.attempts)
	}
	if len(*waits) != 1 || (*waits)[0] != 2*time.Second {
		t.Fatalf("waits = %v, want the 2s Telegram asked for", *waits)
	}
}

func TestTelegramSendRetriesAreBounded(t *testing.T) {
	waits := recordTelegramWaits(t)
	logs := captureLog(t)
	fake := &tgSendFake{script: []int{429, 429, 429, 429, 429, 429}, retry: 600}
	bridge := newTelegramSendBridge(t)
	twoParts := strings.Repeat("a", 4000) + strings.Repeat("b", 100)

	bridge.tgSendMessage(context.Background(), fake.client(), 7, twoParts)

	if fake.attempts != 1+tgMaxSendRetries || len(fake.delivered) != 0 {
		t.Fatalf("attempts=%d delivered=%d, want %d attempts on the first part and then a stop", fake.attempts, len(fake.delivered), 1+tgMaxSendRetries)
	}
	for _, wait := range *waits {
		if wait > tgMaxRetryAfter {
			t.Fatalf("waited %v for a retry, the bound is %v", wait, tgMaxRetryAfter)
		}
	}
	failures := logs.lines("[telegram] sendMessage")
	if len(failures) != 1 || !strings.Contains(failures[0], "2 of 2") || strings.Contains(failures[0], "telegram-token") {
		t.Fatalf("undelivered parts were not logged once without the token: %q", failures)
	}
}

func TestTelegramSendDoesNotDropTheRestSilently(t *testing.T) {
	recordTelegramWaits(t)
	logs := captureLog(t)
	fake := &tgSendFake{script: []int{http.StatusOK, http.StatusBadRequest}}
	bridge := newTelegramSendBridge(t)
	threeParts := strings.Repeat("a", 4000) + strings.Repeat("b", 4000) + strings.Repeat("c", 100)

	bridge.tgSendMessage(context.Background(), fake.client(), 7, threeParts)

	if len(fake.delivered) != 2 || !strings.HasPrefix(fake.delivered[0], "aaa") || !strings.Contains(fake.delivered[1], "could not be delivered") {
		t.Fatalf("delivered %d messages, want part one and then a notice that the rest is missing: %.60q", len(fake.delivered), fake.delivered)
	}
	if failures := logs.lines("[telegram] sendMessage"); len(failures) != 1 || !strings.Contains(failures[0], "2 of 3") || !strings.Contains(failures[0], "HTTP 400") {
		t.Fatalf("undelivered parts were not logged: %q", failures)
	}
}

func TestTelegramSendsAPlaceholderForAnEmptyReply(t *testing.T) {
	for _, empty := range []string{"", "  \n\t"} {
		fake := &tgSendFake{}
		bridge := newTelegramSendBridge(t)

		bridge.tgSendMessage(context.Background(), fake.client(), 7, empty)
		bridge.tgSendMessage(withLang(context.Background(), "hu"), fake.client(), 7, empty)

		if len(fake.delivered) != 2 || fake.delivered[0] != "(empty reply)" || fake.delivered[1] != "(üres válasz)" {
			t.Fatalf("empty text %q was sent as %q, want the translated placeholder", empty, fake.delivered)
		}
	}
}

type tgPollStep struct {
	status int
	body   string
}

// runTelegramPollScript runs the polling loop against scripted getUpdates
// replies and stops it once the script is used up.
func runTelegramPollScript(t *testing.T, steps ...tgPollStep) {
	t.Helper()
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	script := make(chan tgPollStep, len(steps))
	for _, step := range steps {
		script <- step
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	useTelegramClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/getUpdates") {
			return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
		}
		select {
		case step := <-script:
			return telegramStatusResponse(req, step.status, step.body), nil
		default:
			select {
			case finished <- struct{}{}:
			case <-req.Context().Done():
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
	})})
	bridge := newTelegramSendBridge(t)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		bridge.startTelegramBot(ctx)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Errorf("the polling loop did not get through its script in time")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Errorf("the polling loop did not stop")
	}
}

func TestTelegramPollingBacksOffExponentially(t *testing.T) {
	waits := recordTelegramWaits(t)
	logs := captureLog(t)
	conflict := tgPollStep{http.StatusConflict, `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`}
	steps := []tgPollStep{}
	for i := 0; i < 8; i++ {
		steps = append(steps, conflict)
	}
	steps = append(steps,
		tgPollStep{http.StatusOK, `{"ok":true,"result":[]}`},
		tgPollStep{http.StatusTooManyRequests, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 30","parameters":{"retry_after":30}}`},
		tgPollStep{http.StatusOK, `{"ok":true,"result":[]}`},
	)

	runTelegramPollScript(t, steps...)

	want := []time.Duration{3, 6, 12, 24, 48, 96, 120, 120, 30}
	if len(*waits) != len(want) {
		t.Fatalf("waits = %v, want %d of them", *waits, len(want))
	}
	for i, seconds := range want {
		if (*waits)[i] != seconds*time.Second {
			t.Fatalf("wait %d = %v, want %v (all: %v)", i, (*waits)[i], seconds*time.Second, *waits)
		}
	}
	polling := logs.lines("[telegram] polling")
	if len(polling) != 4 || !strings.Contains(polling[0], "409") || !strings.Contains(polling[1], "recovered") ||
		!strings.Contains(polling[2], "429") || !strings.Contains(polling[3], "recovered") {
		t.Fatalf("polling state changes were not logged exactly once each:\n%s", strings.Join(polling, "\n"))
	}
	if strings.Contains(strings.Join(polling, "\n"), "telegram-token") {
		t.Fatalf("the bot token reached the log")
	}
}

func TestTelegramPollingAsksForSmallBatches(t *testing.T) {
	recordTelegramWaits(t)
	queries := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case queries <- req.URL.RawQuery:
		default:
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":[]}`), nil
	})}

	if _, err := newTelegramSendBridge(t).tgGetUpdates(ctx, client, 5); err != nil {
		t.Fatal(err)
	}
	if query := <-queries; !strings.Contains(query, fmt.Sprintf("limit=%d", tgPollLimit)) || !strings.Contains(query, "offset=5") {
		t.Fatalf("getUpdates query = %q, want a bounded batch", query)
	}
}
