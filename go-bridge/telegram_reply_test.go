package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// tgDeadlineFake is a Telegram API double that behaves like a real HTTP
// client towards contexts: a call made on an ended context fails at once.
type tgDeadlineFake struct {
	mu    sync.Mutex
	texts []string
}

func (f *tgDeadlineFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/getFile"):
			return telegramHTTPResponse(req, `{"ok":true,"result":{"file_size":4,"file_path":"media/voice.ogg"}}`), nil
		case strings.Contains(req.URL.Path, "/file/bot"):
			return telegramHTTPResponse(req, "oggs"), nil
		case strings.HasSuffix(req.URL.Path, "/sendMessage"):
			var body struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			f.mu.Lock()
			f.texts = append(f.texts, body.Text)
			f.mu.Unlock()
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":3}}`), nil
	})}
}

func (f *tgDeadlineFake) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.texts, "\n")
}

// tgHangUntilDeadline is a device call that only ends with its context, as a
// request does that waits for the inference slot or a cold model start.
func tgHangUntilDeadline(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestTelegramTellsTheUserWhenARequestTookTooLong(t *testing.T) {
	cases := []struct {
		name    string
		message tgMessage
		hangs   string
	}{
		{"chat", tgMessage{Text: "what is the weather"}, "/v1/chat/completions"},
		{"ask", tgMessage{Text: "/ask what is the weather"}, "/v1/chat/completions"},
		{"load", tgMessage{Text: "/load some-model"}, "/api/v1/models/running"},
		{"img", tgMessage{Text: "/img a lighthouse"}, "/v1/images/generations"},
		{"tts", tgMessage{Text: "/tts good morning"}, "/v1/audio/speech"},
		{"voice", tgMessage{Voice: &tgFileObj{FileID: "voice-1"}}, "/v1/audio/transcriptions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){tc.hangs: tgHangUntilDeadline})
			bridge := newTelegramMediaBridge(t, device)
			fake := &tgDeadlineFake{}
			message := tc.message
			message.MessageID, message.From, message.Chat = 1, &tgUser{ID: 7}, tgChat{ID: 7}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
			defer cancel()

			bridge.handleTGMessage(ctx, fake.client(), &message)

			if got := fake.sent(); !strings.Contains(got, "took too long") {
				t.Fatalf("after the handler deadline the user got %q, want the took-too-long message", got)
			}
		})
	}
	if hungarian := tr("hu", "telegram.took_too_long"); hungarian == tr("en", "telegram.took_too_long") {
		t.Fatalf("the took-too-long message has no Hungarian text")
	}
}

// A question that waits longer than the upstream timeout (for the inference
// slot, or a cold model start) and is then answered must reach the user.
func TestTelegramDeliversAnAnswerSlowerThanTheUpstreamTimeout(t *testing.T) {
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	const upstreamTimeout = 200 * time.Millisecond
	device := tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/chat/completions": func(req *http.Request) (*http.Response, error) {
			select {
			case <-time.After(upstreamTimeout + upstreamTimeout/2):
				return telegramHTTPResponse(req, `{"choices":[{"message":{"content":"late but complete answer"}}]}`), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		},
	})
	bridge := newTelegramMediaBridge(t, device)
	bridge.cfg.Timeout = upstreamTimeout
	fake := &tgDeadlineFake{}

	bridge.tgDispatchUpdate(context.Background(), fake.client(), tgUpdate{UpdateID: 1, Message: &tgMessage{
		MessageID: 1, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Text: "a slow question",
	}})
	waitTelegramHandlersIdle(t)

	if got := fake.sent(); !strings.Contains(got, "late but complete answer") {
		t.Fatalf("the user got %q, want the slow answer", got)
	}
}

func TestTelegramHandlerDeadlineLeavesRoomAfterTheUpstreamTimeout(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{Timeout: 240 * time.Second})
	if margin := bridge.tgUpdateTimeout() - bridge.cfg.Timeout; margin < 2*time.Minute {
		t.Fatalf("handler deadline is only %s after the upstream timeout; a cold model start takes up to 2 minutes", margin)
	}
}

// The reply of a handler whose deadline has passed is sent on a context of
// its own, within a short budget.
func TestTelegramReplyOutlivesTheHandlerDeadline(t *testing.T) {
	bridge := newTelegramSendBridge(t)
	fake := &tgDeadlineFake{}
	ctx, cancel := context.WithTimeout(tgLangContext(context.Background(), &tgUser{ID: 7, LanguageCode: "hu"}), time.Millisecond)
	defer cancel()
	<-ctx.Done()

	bridge.tgReply(ctx, fake.client(), 7, "HTTP 502: context deadline exceeded")

	if got := fake.sent(); got != tr("hu", "telegram.took_too_long") {
		t.Fatalf("reply after the deadline = %q, want the translated took-too-long text", got)
	}
	fake = &tgDeadlineFake{}
	bridge.tgReply(context.Background(), fake.client(), 7, "an ordinary reply")
	if got := fake.sent(); got != "an ordinary reply" {
		t.Fatalf("reply within the deadline = %q", got)
	}
}
