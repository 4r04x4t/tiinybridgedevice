package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	tgMaxSendRetries   = 2                // retries of one message part after a 429
	tgMaxRetryAfter    = 5 * time.Second  // longest wait honoured before one retry
	tgMaxAPIReplyBytes = 4 << 10          // error reply of a Bot API call
	tgPollLimit        = 10               // updates per getUpdates call
	tgMaxUpdatesBytes  = 1 << 20          // one getUpdates reply
	tgPollBaseBackoff  = 3 * time.Second  // first wait after a failed getUpdates
	tgMaxPollBackoff   = 2 * time.Minute  // longest wait between getUpdates attempts
	tgMessageUnits     = 4000             // one message part, in UTF-16 units
	tgSendNoticeBudget = 10 * time.Second // the "rest is missing" notice
	tgReplyBudget      = 30 * time.Second // delivery of a handler's final reply, also after its deadline
)

// tgWait waits for d and reports whether it did so without ctx ending. Tests
// replace it to see the waits without spending them.
var tgWait = func(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// tgAPIError is a Bot API call that Telegram answered with an error status.
type tgAPIError struct {
	method      string
	status      int
	description string
	retryAfter  time.Duration
}

func (e *tgAPIError) Error() string {
	return fmt.Sprintf("Telegram %s failed: HTTP %d %s", e.method, e.status, e.description)
}

// tgAPIFailure reads the (small) error reply of a Bot API call.
func tgAPIFailure(method string, resp *http.Response) *tgAPIError {
	var reply struct {
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, tgMaxAPIReplyBytes))
	_ = json.Unmarshal(raw, &reply)
	return &tgAPIError{
		method: method, status: resp.StatusCode, description: reply.Description,
		retryAfter: time.Duration(max(reply.Parameters.RetryAfter, 0)) * time.Second,
	}
}

// tgPostJSON makes one Bot API call and returns a *tgAPIError when Telegram
// refuses it, with an error status or with "ok": false in the reply.
func (b *Bridge) tgPostJSON(ctx context.Context, client *http.Client, method string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/bot%s/%s", telegramAPIBase, b.cfg.TGToken, method), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return tgAPIFailure(method, resp)
	}
	// A reply that is cut at the read limit or is not JSON counts as accepted:
	// the status said so, and a refusal is always short.
	var reply struct {
		OK          *bool  `json:"ok"`
		Description string `json:"description"`
	}
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, tgMaxAPIReplyBytes))
	if json.Unmarshal(answer, &reply) == nil && reply.OK != nil && !*reply.OK {
		return &tgAPIError{method: method, status: resp.StatusCode, description: reply.Description}
	}
	return nil
}

// tgCallAPI makes a Bot API call. After a 429 it waits as long as Telegram
// asks, but at most tgMaxRetryAfter, and tries again at most tgMaxSendRetries
// times.
func (b *Bridge) tgCallAPI(ctx context.Context, client *http.Client, method string, payload any) error {
	for attempt := 0; ; attempt++ {
		err := b.tgPostJSON(ctx, client, method, payload)
		var refused *tgAPIError
		if !errors.As(err, &refused) || refused.status != http.StatusTooManyRequests || attempt >= tgMaxSendRetries {
			return err
		}
		if !tgWait(ctx, min(max(refused.retryAfter, time.Second), tgMaxRetryAfter)) {
			return ctx.Err()
		}
	}
}

// tgCallLogged is tgCallAPI for a call whose failure the caller cannot act
// on (a keyboard, a button answer, an edit, the command menu): the failure is
// logged once, without the bot token.
func (b *Bridge) tgCallLogged(ctx context.Context, client *http.Client, method string, payload any) {
	if b.cfg.TGToken == "" || client == nil {
		return
	}
	if err := b.tgCallAPI(ctx, client, method, payload); err != nil {
		log.Printf("[telegram] %s failed: %s", method, scrubSecrets(err.Error()))
	}
}

// tgSendPart sends one message part, with the bounded retry of tgCallAPI.
func (b *Bridge) tgSendPart(ctx context.Context, client *http.Client, chatID int64, part string) error {
	return b.tgCallAPI(ctx, client, "sendMessage", map[string]any{"chat_id": chatID, "text": part})
}

// tgSendMessage sends text to a chat in parts of at most tgMessageUnits. An
// empty text becomes a translated placeholder, so the user always gets an
// answer. When a part cannot be delivered the rest is not sent out of order:
// the loss is logged and, if the reply was already begun, the user is told.
func (b *Bridge) tgSendMessage(ctx context.Context, client *http.Client, chatID int64, text string) {
	if b.cfg.TGToken == "" || client == nil {
		return
	}
	text = b.scrubOwnSecrets(scrubTelegramURLs(text))
	if strings.TrimSpace(text) == "" {
		text = trCtx(ctx, "telegram.empty_reply")
	}
	parts := splitTelegramChunks(text, tgMessageUnits)
	for i, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue // Telegram refuses a message without text
		}
		err := b.tgSendPart(ctx, client, chatID, part)
		if err == nil {
			continue
		}
		log.Printf("[telegram] sendMessage to chat %d failed, %d of %d parts not delivered: %s",
			chatID, len(parts)-i, len(parts), scrubSecrets(err.Error()))
		if i > 0 {
			b.tgSendIncompleteNotice(ctx, client, chatID)
		}
		return
	}
}

// tgSendIncompleteNotice tells the user, with one attempt, that the reply
// above was cut short.
func (b *Bridge) tgSendIncompleteNotice(ctx context.Context, client *http.Client, chatID int64) {
	noticeCtx, cancel := context.WithTimeout(withLang(context.Background(), langFromContext(ctx)), tgSendNoticeBudget)
	defer cancel()
	_ = b.tgPostJSON(noticeCtx, client, "sendMessage", map[string]any{
		"chat_id": chatID, "text": trCtx(noticeCtx, "telegram.reply_incomplete"),
	})
}

func (b *Bridge) tgGetUpdates(ctx context.Context, client *http.Client, offset int64) ([]tgUpdate, error) {
	url := fmt.Sprintf("%s/bot%s/getUpdates?timeout=30&limit=%d&offset=%d", telegramAPIBase, b.cfg.TGToken, tgPollLimit, offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, tgAPIFailure("getUpdates", resp)
	}
	var parsed tgUpdateResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, tgMaxUpdatesBytes)).Decode(&parsed); err != nil {
		return nil, err
	}
	if !parsed.OK {
		return nil, &tgAPIError{method: "getUpdates", status: resp.StatusCode, description: "ok=false"}
	}
	return parsed.Result, nil
}

// tgPollMonitor turns getUpdates failures into a bounded exponential backoff
// and logs the polling state only when it changes.
type tgPollMonitor struct {
	state   string
	backoff time.Duration
}

func tgPollStateOf(err error) string {
	var refused *tgAPIError
	switch {
	case !errors.As(err, &refused):
		return "network error"
	case refused.status == http.StatusConflict:
		return "HTTP 409, another consumer is using this bot token"
	default:
		return fmt.Sprintf("HTTP %d", refused.status)
	}
}

// failed records a failed getUpdates and returns how long to wait before the
// next one: 3s, doubled each time up to tgMaxPollBackoff, or longer when
// Telegram names a retry time (bounded the same way).
func (m *tgPollMonitor) failed(err error) time.Duration {
	if state := tgPollStateOf(err); state != m.state {
		m.state = state
		log.Printf("[telegram] polling failed (%s), retrying with backoff: %s", state, scrubSecrets(err.Error()))
	}
	m.backoff = min(max(m.backoff*2, tgPollBaseBackoff), tgMaxPollBackoff)
	var refused *tgAPIError
	if errors.As(err, &refused) {
		return max(m.backoff, min(refused.retryAfter, tgMaxPollBackoff))
	}
	return m.backoff
}

func (m *tgPollMonitor) succeeded() {
	if m.state != "" {
		log.Printf("[telegram] polling recovered (was: %s)", m.state)
	}
	m.state, m.backoff = "", 0
}

// tgReply sends the final reply of an update handler. It goes out on a
// context of its own with a short budget: after a long wait for the
// inference slot or a cold model start the deadline of the handler may have
// passed, and a reply sent on that context would be lost. When the deadline
// did pass, text only describes the call that was cut off, so the user is
// told that the request took too long instead.
func (b *Bridge) tgReply(ctx context.Context, client *http.Client, chatID int64, text string) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		text = trCtx(ctx, "telegram.took_too_long")
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tgReplyBudget)
	defer cancel()
	b.tgSendMessage(sendCtx, client, chatID, text)
}

// tgTypingInterval is how often the "typing" chat action is renewed; Telegram
// shows it for about five seconds.
var tgTypingInterval = 4 * time.Second

func (b *Bridge) tgSendTyping(ctx context.Context, tgClient *http.Client, chatID int64) {
	if b.cfg.TGToken == "" || tgClient == nil {
		return
	}
	// The indicator is a courtesy: a failed call is neither retried nor logged.
	_ = b.tgPostJSON(ctx, tgClient, "sendChatAction", map[string]any{"chat_id": chatID, "action": "typing"})
}

// tgShowTyping keeps the "typing" indicator on in a chat while a request is
// being processed, so the user does not look at a silent chat for minutes. It
// sends one chat action every tgTypingInterval until the returned function
// is called or ctx (the deadline of the handler) ends. The returned function
// waits until no further action can be sent.
func (b *Bridge) tgShowTyping(ctx context.Context, tgClient *http.Client, chatID int64) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	b.goSafe("telegram-typing", func() {
		defer close(done)
		ticker := time.NewTicker(tgTypingInterval)
		defer ticker.Stop()
		for ctx.Err() == nil {
			b.tgSendTyping(ctx, tgClient, chatID)
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	})
	return func() {
		cancel()
		<-done
	}
}
