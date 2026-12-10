package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tgPollFake is a Telegram API double for the polling loop: getUpdates hands
// out the queued batches and then waits like a long poll, every other call
// goes to the handler.
type tgPollFake struct {
	batches chan string
	handle  func(method string, body map[string]any, req *http.Request) (*http.Response, error)
}

func newTGPollFake(batches ...string) *tgPollFake {
	fake := &tgPollFake{batches: make(chan string, 16)}
	for _, batch := range batches {
		fake.batches <- batch
	}
	return fake
}

func (f *tgPollFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		if method == "getUpdates" {
			select {
			case batch := <-f.batches:
				return telegramHTTPResponse(req, batch), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		var body map[string]any
		if req.Body != nil {
			_ = json.NewDecoder(req.Body).Decode(&body)
		}
		if f.handle != nil {
			return f.handle(method, body, req)
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	})}
}

func tgTestMessageUpdate(id int, user int64, text string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"from":{"id":%d},"chat":{"id":%d},"text":%q}}`, id, id, user, user, text)
}

func tgTestBatch(updates ...string) string {
	return `{"ok":true,"result":[` + strings.Join(updates, ",") + `]}`
}

// runTelegramBot starts the polling loop against the fake and returns a
// function that stops it and waits until it has returned.
func runTelegramBot(t *testing.T, bridge *Bridge, fake *tgPollFake) (stop func()) {
	t.Helper()
	useTelegramClient(t, fake.client())
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		bridge.startTelegramBot(ctx)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Errorf("the polling loop did not stop")
			}
			waitTelegramHandlersIdle(t)
		})
	}
	t.Cleanup(stop)
	return stop
}

func useTelegramUpdateSlots(t *testing.T, handlers int) {
	t.Helper()
	previousUpdates, previousControl, previousBusy := tgUpdateSlots, tgControlSlots, tgBusySlots
	tgUpdateSlots = make(chan struct{}, handlers)
	// No separate allowance for control commands, so that handlers counts
	// every handler of the test; useTelegramControlSlots adds one.
	tgControlSlots = make(chan struct{})
	tgBusySlots = make(chan struct{}, tgMaxBusyReplies)
	t.Cleanup(func() { tgUpdateSlots, tgControlSlots, tgBusySlots = previousUpdates, previousControl, previousBusy })
}

// waitTelegramHandlersIdle waits until every handler and busy reply of the
// test has ended, so none of them outlives the doubles the test installed.
func waitTelegramHandlersIdle(t *testing.T) {
	t.Helper()
	for _, slots := range []chan struct{}{tgUpdateSlots, tgControlSlots, tgBusySlots} {
		for i := 0; i < cap(slots); i++ {
			select {
			case slots <- struct{}{}:
			case <-time.After(5 * time.Second):
				t.Errorf("Telegram handlers are still running")
				return
			}
		}
		for i := 0; i < cap(slots); i++ {
			<-slots
		}
	}
}

func newTelegramPollingBridge(t *testing.T, timeout time.Duration) *Bridge {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: "127.0.0.1:1", TGToken: "telegram-token", TGAllowedUsers: "7", TGModel: "chat-model", Timeout: timeout,
	})
	bridge.httpClient = telegramDeviceTestClient()
	return bridge
}

func TestTelegramPollingGivesEachUpdateItsOwnDeadline(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	bridge := newTelegramPollingBridge(t, 150*time.Millisecond)
	fake := newTGPollFake(tgTestBatch(tgTestMessageUpdate(1, 7, "/help")))
	ended := make(chan error, 1)
	fake.handle = func(method string, _ map[string]any, req *http.Request) (*http.Response, error) {
		if method != "sendMessage" {
			return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
		}
		// A Telegram call that never answers: only the handler's own
		// deadline can end it while the bot keeps running.
		<-req.Context().Done()
		ended <- req.Context().Err()
		return nil, req.Context().Err()
	}
	runTelegramBot(t, bridge, fake)

	select {
	case err := <-ended:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the handler ended with %v, want its own deadline", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("a stuck handler was still running long after the request timeout")
	}
}

func TestTelegramPollingAnswersBusyInsteadOfQueueing(t *testing.T) {
	useTelegramUpdateSlots(t, 1)
	bridge := newTelegramPollingBridge(t, 5*time.Second)
	fake := newTGPollFake(tgTestBatch(
		tgTestMessageUpdate(1, 7, "/help"),
		tgTestMessageUpdate(2, 7, "/help"),
		tgTestMessageUpdate(3, 7, "/help"),
	))
	release := make(chan struct{})
	var running, mostRunning atomic.Int32
	busy := make(chan string, 4)
	fake.handle = func(method string, body map[string]any, req *http.Request) (*http.Response, error) {
		text, _ := body["text"].(string)
		switch {
		case method != "sendMessage":
		case strings.Contains(text, "Bot Commands"):
			if now := running.Add(1); now > mostRunning.Load() {
				mostRunning.Store(now)
			}
			<-release
			running.Add(-1)
		default:
			busy <- text
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	}
	stop := runTelegramBot(t, bridge, fake)

	select {
	case text := <-busy:
		if !strings.Contains(text, "busy") {
			t.Fatalf("reply while every handler was taken = %q, want the busy text", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no busy reply although the only handler slot was taken")
	}
	close(release)
	stop()
	if mostRunning.Load() != 1 {
		t.Fatalf("%d handlers ran at once, the cap is 1", mostRunning.Load())
	}
	if hungarian := tr("hu", "telegram.busy"); !strings.Contains(hungarian, "elfoglalva") {
		t.Fatalf("Hungarian busy text = %q", hungarian)
	}
}

func TestTelegramBusyCallbackGetsAToast(t *testing.T) {
	useTelegramUpdateSlots(t, 1)
	tgUpdateSlots <- struct{}{} // the only handler is taken
	t.Cleanup(func() { <-tgUpdateSlots })
	bridge := newTelegramPollingBridge(t, 5*time.Second)
	fake := newTGPollFake()
	answers := make(chan map[string]any, 2)
	fake.handle = func(method string, body map[string]any, req *http.Request) (*http.Response, error) {
		answers <- map[string]any{"method": method, "body": body}
		return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
	}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgUpdate{UpdateID: 4, CallbackQuery: &tgCallbackQuery{
		ID: "cb-9", From: &tgUser{ID: 7}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: 7}}, Data: "menu:status",
	}})

	select {
	case answer := <-answers:
		body, _ := answer["body"].(map[string]any)
		text, _ := body["text"].(string)
		if answer["method"] != "answerCallbackQuery" || body["callback_query_id"] != "cb-9" || !strings.Contains(text, "busy") {
			t.Fatalf("busy button press got %v", answer)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("a button press was dropped silently while the bot was busy")
	}
}

func TestTelegramWebhookSharesTheHandlerCap(t *testing.T) {
	useTelegramUpdateSlots(t, 1)
	tgUpdateSlots <- struct{}{} // the only handler is taken
	t.Cleanup(func() { <-tgUpdateSlots })
	fake := newTGPollFake()
	texts := make(chan string, 2)
	fake.handle = func(method string, body map[string]any, req *http.Request) (*http.Response, error) {
		if text, ok := body["text"].(string); ok && method == "sendMessage" {
			texts <- text
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	}
	useTelegramClient(t, fake.client())
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: "127.0.0.1:1", TGToken: "telegram-token", TGWebhookSecret: "hook-secret", TGAllowedUsers: "7", Timeout: 2 * time.Second,
	})

	req := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(tgTestMessageUpdate(5, 7, "/help")))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "hook-secret")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d", rec.Code)
	}
	select {
	case text := <-texts:
		if !strings.Contains(text, "busy") {
			t.Fatalf("webhook reply while every handler was taken = %q, want the busy text", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no busy reply in webhook mode")
	}
}

func TestTelegramUpdatesFromStrangersAreIgnored(t *testing.T) {
	useTelegramUpdateSlots(t, 2)
	bridge := newTelegramPollingBridge(t, time.Second)
	fake := newTGPollFake()
	var calls atomic.Int32
	fake.handle = func(_ string, _ map[string]any, req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
	}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgUpdate{UpdateID: 1, Message: &tgMessage{
		MessageID: 1, From: &tgUser{ID: 99}, Chat: tgChat{ID: 99}, Text: "/help",
	}})
	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgUpdate{UpdateID: 2, CallbackQuery: &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: 99}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: 99}}, Data: "menu:status",
	}})
	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgUpdate{UpdateID: 3})
	waitTelegramHandlersIdle(t)

	if calls.Load() != 0 {
		t.Fatalf("an update from a stranger caused %d Telegram calls", calls.Load())
	}
}
