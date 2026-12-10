package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tgScriptedAPI answers every Bot API call from a script of replies (a plain
// success once the script is used up) and counts the calls by method.
type tgScriptedAPI struct {
	mu      sync.Mutex
	script  []func(req *http.Request) *http.Response
	methods []string
}

func (f *tgScriptedAPI) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_, _ = io.Copy(io.Discard, req.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.methods = append(f.methods, req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:])
		if len(f.script) == 0 {
			return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
		}
		reply := f.script[0]
		f.script = f.script[1:]
		return reply(req), nil
	})}
}

func (f *tgScriptedAPI) calls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.methods, " ")
}

func tgTooManyRequests(req *http.Request) *http.Response {
	return telegramStatusResponse(req, http.StatusTooManyRequests,
		`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 3","parameters":{"retry_after":3}}`)
}

func tgBadRequest(req *http.Request) *http.Response {
	return telegramStatusResponse(req, http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
}

func tgNotOK(req *http.Request) *http.Response {
	return telegramHTTPResponse(req, `{"ok":false,"description":"refused without an error status"}`)
}

// tgCheckedCalls are the Bot API helpers that used to ignore the outcome of
// their call.
var tgCheckedCalls = []struct {
	method string
	call   func(b *Bridge, client *http.Client)
}{
	{"sendMessage", func(b *Bridge, client *http.Client) {
		b.tgSendWithKeyboard(context.Background(), client, 7, "choose", [][]tgInlineButton{{{Text: "Status", CallbackData: "menu:status"}}})
	}},
	{"answerCallbackQuery", func(b *Bridge, client *http.Client) {
		b.tgAnswerCallbackQuery(context.Background(), client, "cb-1", "OK")
	}},
	{"editMessageText", func(b *Bridge, client *http.Client) {
		b.tgEditMessage(context.Background(), client, 7, 12, "edited")
	}},
	{"setMyCommands", func(b *Bridge, client *http.Client) {
		b.tgSetMyCommands(context.Background(), client)
	}},
}

func TestTelegramAPICallsRetryAfterARateLimit(t *testing.T) {
	for _, tc := range tgCheckedCalls {
		t.Run(tc.method, func(t *testing.T) {
			waits := recordTelegramWaits(t)
			fake := &tgScriptedAPI{script: []func(*http.Request) *http.Response{tgTooManyRequests}}
			bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token"})

			tc.call(bridge, fake.client())

			if got := fake.calls(); got != tc.method+" "+tc.method {
				t.Fatalf("calls after one 429 = %q, want a second attempt", got)
			}
			if len(*waits) != 1 || (*waits)[0] != 3*time.Second {
				t.Fatalf("waits = %v, want the 3s Telegram asked for", *waits)
			}
		})
	}
}

func TestTelegramAPICallRetriesAreBounded(t *testing.T) {
	recordTelegramWaits(t)
	logs := captureLog(t)
	script := make([]func(*http.Request) *http.Response, 10)
	for i := range script {
		script[i] = tgTooManyRequests
	}
	fake := &tgScriptedAPI{script: script}
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token"})

	bridge.tgAnswerCallbackQuery(context.Background(), fake.client(), "cb-1", "OK")

	if got := strings.Count(fake.calls(), "answerCallbackQuery"); got != 1+tgMaxSendRetries {
		t.Fatalf("%d attempts under a lasting rate limit, want %d", got, 1+tgMaxSendRetries)
	}
	if lines := logs.lines("answerCallbackQuery failed"); len(lines) != 1 {
		t.Fatalf("log lines = %q, want one", lines)
	}
}

func TestTelegramAPICallFailuresAreLoggedOnce(t *testing.T) {
	refusals := map[string]func(*http.Request) *http.Response{"HTTP 400": tgBadRequest, "ok=false": tgNotOK}
	for name, refusal := range refusals {
		for _, tc := range tgCheckedCalls {
			t.Run(name+" "+tc.method, func(t *testing.T) {
				logs := captureLog(t)
				fake := &tgScriptedAPI{script: []func(*http.Request) *http.Response{refusal}}
				bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token"})

				tc.call(bridge, fake.client())

				lines := logs.lines("[telegram] " + tc.method + " failed")
				if len(lines) != 1 || strings.Contains(lines[0], "telegram-token") {
					t.Fatalf("a refused %s left the log lines %q, want one without the bot token", tc.method, lines)
				}
				if got := fake.calls(); got != tc.method {
					t.Fatalf("calls = %q, a refusal other than 429 must not be retried", got)
				}
			})
		}
	}
}

// tgTypingFake counts the "typing" chat actions and the messages per chat.
type tgTypingFake struct {
	typing atomic.Int32
	mu     sync.Mutex
	texts  []string
}

func (f *tgTypingFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		var body struct {
			ChatID int64  `json:"chat_id"`
			Action string `json:"action"`
			Text   string `json:"text"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		switch {
		case strings.HasSuffix(req.URL.Path, "/sendChatAction"):
			if body.Action == "typing" && body.ChatID == 7 {
				f.typing.Add(1)
			}
		case strings.HasSuffix(req.URL.Path, "/sendMessage"):
			f.mu.Lock()
			f.texts = append(f.texts, body.Text)
			f.mu.Unlock()
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	})}
}

func (f *tgTypingFake) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.texts, "\n")
}

func useTelegramTypingInterval(t *testing.T, interval time.Duration) {
	t.Helper()
	previous := tgTypingInterval
	tgTypingInterval = interval
	t.Cleanup(func() { tgTypingInterval = previous })
}

// While a question waits for the model the user sees the typing indicator,
// renewed every few seconds, and it stops with the answer.
func TestTelegramShowsTypingWhileAChatIsProcessed(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramTypingInterval(t, 5*time.Millisecond)
	release := make(chan struct{})
	bridge := newTelegramMediaBridge(t, tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/chat/completions": func(req *http.Request) (*http.Response, error) {
			select {
			case <-release:
				return telegramHTTPResponse(req, `{"choices":[{"message":{"content":"the answer"}}]}`), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		},
	}))
	fake := &tgTypingFake{}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgTextUpdate(1, "a question"))
	waitFor(t, "the typing action to be renewed", func() bool { return fake.typing.Load() >= 3 })
	if got := fake.sent(); got != "" {
		t.Fatalf("the bot answered %q before the model did", got)
	}
	close(release)
	waitTelegramHandlersIdle(t)

	if got := fake.sent(); got != "the answer" {
		t.Fatalf("the bot sent %q, want the answer", got)
	}
	after := fake.typing.Load()
	time.Sleep(40 * time.Millisecond)
	if now := fake.typing.Load(); now != after {
		t.Fatalf("typing actions went on after the answer: %d, then %d", after, now)
	}
}

func TestTelegramTypingEndsWithTheHandlerDeadline(t *testing.T) {
	useTelegramTypingInterval(t, 5*time.Millisecond)
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token"})
	fake := &tgTypingFake{}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	stop := bridge.tgShowTyping(ctx, fake.client(), 7)
	<-ctx.Done()
	time.Sleep(20 * time.Millisecond)
	atDeadline := fake.typing.Load()
	time.Sleep(40 * time.Millisecond)
	stop()

	if atDeadline < 2 || fake.typing.Load() != atDeadline {
		t.Fatalf("typing actions: %d at the deadline, %d later", atDeadline, fake.typing.Load())
	}
}

func TestTelegramControlCommandsShowNoTyping(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramControlSlots(t, tgMaxControlHandlers)
	useTelegramTypingInterval(t, 5*time.Millisecond)
	bridge := newTelegramPollingBridge(t, 5*time.Second)
	fake := &tgTypingFake{}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgTextUpdate(1, "/status"))
	waitTelegramHandlersIdle(t)

	if got := fake.typing.Load(); got != 0 || !strings.Contains(fake.sent(), "reachable") {
		t.Fatalf("/status sent %d typing actions and answered %q", got, fake.sent())
	}
}
