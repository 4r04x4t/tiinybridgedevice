package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// useTelegramControlSlots sets the allowance for control commands and button
// presses; call it after useTelegramUpdateSlots, which switches it off.
func useTelegramControlSlots(t *testing.T, handlers int) {
	t.Helper()
	previous := tgControlSlots
	tgControlSlots = make(chan struct{}, handlers)
	t.Cleanup(func() { tgControlSlots = previous })
}

// occupyTelegramHandlers takes every ordinary handler slot, as chat messages
// do that wait for the inference slot.
func occupyTelegramHandlers(t *testing.T) {
	t.Helper()
	slots := tgUpdateSlots
	for i := 0; i < cap(slots); i++ {
		slots <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < cap(slots); i++ {
			<-slots
		}
	})
}

// tgControlFake records what the bot sent, by Bot API method.
type tgControlFake struct {
	mu    sync.Mutex
	calls []string
	hang  chan struct{} // when set, sendMessage waits for it
}

func (f *tgControlFake) client() *http.Client {
	fake := newTGPollFake()
	fake.handle = func(method string, body map[string]any, req *http.Request) (*http.Response, error) {
		if f.hang != nil && method == "sendMessage" {
			select {
			case <-f.hang:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		text, _ := body["text"].(string)
		f.mu.Lock()
		f.calls = append(f.calls, method+": "+text)
		f.mu.Unlock()
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	}
	return fake.client()
}

func (f *tgControlFake) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func tgTextUpdate(id int64, text string) tgUpdate {
	return tgUpdate{UpdateID: id, Message: &tgMessage{MessageID: id, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Text: text}}
}

func tgButtonUpdate(id int64, data string) tgUpdate {
	return tgUpdate{UpdateID: id, CallbackQuery: &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: 7}, Message: &tgMessage{MessageID: id, Chat: tgChat{ID: 7}}, Data: data,
	}}
}

// Four chat messages waiting for the inference slot hold every handler. The
// commands that would free the queue or show what is going on, and button
// presses, must still be answered.
func TestTelegramControlCommandsAreNotStarvedByChat(t *testing.T) {
	clearTelegramConfirms(t)
	tgConfirmMu.Lock()
	tgConfirmStore["pending"] = pendingConfirm{ChatID: 7, UserID: 7, Command: "/unload_all", ExpiresAt: time.Now().Add(time.Minute)}
	tgConfirmMu.Unlock()
	cases := []struct {
		name   string
		update tgUpdate
		want   string
	}{
		{"/interrupt", tgTextUpdate(1, "/interrupt"), "sendMessage: interrupt_all -> HTTP 200"},
		{"/status", tgTextUpdate(2, "/status"), "reachable (HTTP 200)"},
		{"/menu", tgTextUpdate(3, "/menu"), "Tiiny Bridge Menu"},
		{"/help", tgTextUpdate(4, "/help"), "Bot Commands"},
		{"/Interrupt@my_bot", tgTextUpdate(5, "/Interrupt@my_bot"), ""},
		{"menu button", tgButtonUpdate(6, "menu:status"), "reachable (HTTP 200)"},
		{"cancel button", tgButtonUpdate(7, "cxl:pending"), "Canceled."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
			useTelegramControlSlots(t, tgMaxControlHandlers)
			occupyTelegramHandlers(t)
			bridge := newTelegramPollingBridge(t, 5*time.Second)
			fake := &tgControlFake{}

			bridge.tgDispatchUpdate(context.Background(), fake.client(), tc.update)
			waitTelegramControlIdle(t)

			if got := fake.sent(); strings.Contains(got, "busy") || !strings.Contains(got, tc.want) {
				t.Fatalf("with every chat handler taken the bot answered %q, want %q", got, tc.want)
			}
		})
	}
}

func waitTelegramControlIdle(t *testing.T) {
	t.Helper()
	for _, slots := range []chan struct{}{tgControlSlots, tgBusySlots} {
		for i := 0; i < cap(slots); i++ {
			select {
			case slots <- struct{}{}:
			case <-time.After(5 * time.Second):
				t.Fatalf("Telegram control handlers are still running")
			}
		}
		for i := 0; i < cap(slots); i++ {
			<-slots
		}
	}
}

// Inference work does not use the control allowance: it is still refused
// while every ordinary handler is taken.
func TestTelegramChatDoesNotUseTheControlAllowance(t *testing.T) {
	for _, text := range []string{"a question", "/ask a question", "/img a lighthouse", "/regenerate", "/command_added_later"} {
		t.Run(text, func(t *testing.T) {
			useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
			useTelegramControlSlots(t, tgMaxControlHandlers)
			occupyTelegramHandlers(t)
			bridge := newTelegramPollingBridge(t, 5*time.Second)
			fake := &tgControlFake{}

			bridge.tgDispatchUpdate(context.Background(), fake.client(), tgTextUpdate(1, text))
			waitTelegramControlIdle(t)

			if got := fake.sent(); !strings.Contains(got, "busy") {
				t.Fatalf("%q got %q while every chat handler was taken, want the busy text", text, got)
			}
		})
	}
}

// The control allowance is bounded too: beyond it a control command is told
// that the bot is busy.
func TestTelegramControlAllowanceIsBounded(t *testing.T) {
	useTelegramUpdateSlots(t, 1)
	useTelegramControlSlots(t, 2)
	occupyTelegramHandlers(t)
	bridge := newTelegramPollingBridge(t, 5*time.Second)
	hanging := &tgControlFake{hang: make(chan struct{})}
	for id := int64(1); id <= 2; id++ {
		bridge.tgDispatchUpdate(context.Background(), hanging.client(), tgTextUpdate(id, "/help"))
	}
	fake := &tgControlFake{}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgTextUpdate(3, "/help"))

	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(fake.sent(), "busy") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := fake.sent(); !strings.Contains(got, "busy") || strings.Contains(got, "Bot Commands") {
		t.Fatalf("a third control command got %q, want the busy text", got)
	}
	close(hanging.hang)
	waitTelegramControlIdle(t)
}

// A control command answers quickly or not at all, so a hung device cannot
// hold the control allowance for the whole chat deadline.
func TestTelegramControlHandlersHaveAShortDeadline(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{Timeout: 240 * time.Second})
	control, chat := bridge.tgHandlerTimeout(tgUpdateJob{control: true}), bridge.tgHandlerTimeout(tgUpdateJob{})
	if control > time.Minute || chat != bridge.tgUpdateTimeout() {
		t.Fatalf("control deadline = %s, chat deadline = %s", control, chat)
	}
	short := newRouteTestBridge(t, Config{Timeout: 2 * time.Second})
	if got := short.tgHandlerTimeout(tgUpdateJob{control: true}); got != short.tgUpdateTimeout() {
		t.Fatalf("control deadline = %s, want no more than the chat deadline", got)
	}
}
