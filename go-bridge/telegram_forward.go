package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type tgForwardItem struct {
	ChatID    int64
	Kind      string
	FileID    string
	FileName  string
	MimeType  string
	Text      string
	ExpiresAt time.Time
	// Running: an action on this item has been started and has not ended.
	Running bool
}

var (
	tgForwardMu    sync.Mutex
	tgForwardItems = map[string]tgForwardItem{}
)

func hasTGMessageContent(message *tgMessage) bool {
	return message != nil && (strings.TrimSpace(message.Text) != "" ||
		strings.TrimSpace(message.Caption) != "" ||
		len(message.Photo) > 0 || message.Voice != nil || message.Audio != nil || message.Document != nil)
}

func isForwardedTGMessage(message *tgMessage) bool {
	return message != nil &&
		(message.ForwardDate != 0 || message.ForwardFrom != nil || len(message.ForwardOrigin) > 0)
}

func (b *Bridge) handleTGForwardedMessage(ctx context.Context, client *http.Client, message *tgMessage) {
	item := forwardItemFromMessage(message)
	id := strings.TrimPrefix(randID("fw"), "fw_")
	if len(id) > 16 {
		id = id[:16]
	}
	storeTGForwardItem(id, item)
	rows := [][]tgInlineButton{
		{
			{Text: trCtx(ctx, "telegram.forward.summarize"), CallbackData: "proc:" + id + ":summary"},
			{Text: trCtx(ctx, "telegram.forward.translate"), CallbackData: "proc:" + id + ":translate"},
			{Text: trCtx(ctx, "telegram.forward.tasks"), CallbackData: "proc:" + id + ":tasks"},
		},
		{
			{Text: trCtx(ctx, "telegram.forward.explain"), CallbackData: "proc:" + id + ":explain"},
			{Text: trCtx(ctx, "telegram.forward.vault"), CallbackData: "proc:" + id + ":vault"},
			{Text: trCtx(ctx, "telegram.forward.reply"), CallbackData: "proc:" + id + ":reply"},
		},
	}
	b.tgSendWithKeyboard(ctx, client, item.ChatID, trCtx(ctx, "telegram.forward.ask", "kind", tgForwardKindText(ctx, item.Kind)), rows)
}

func forwardItemFromMessage(message *tgMessage) tgForwardItem {
	item := tgForwardItem{
		ChatID:    message.Chat.ID,
		Kind:      "text",
		Text:      strings.TrimSpace(message.Text),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}
	if item.Text == "" {
		item.Text = strings.TrimSpace(message.Caption)
	}
	switch {
	case len(message.Photo) > 0:
		item.Kind = "photo"
		item.FileID = tgPickPhoto(message.Photo, tgMaxPhotoBytes)
	case message.Voice != nil:
		item.Kind = "voice"
		item.FileID = message.Voice.FileID
		item.MimeType = message.Voice.MimeType
		item.FileName = "voice.ogg"
	case message.Audio != nil:
		item.Kind = "audio"
		item.FileID = message.Audio.FileID
		item.MimeType = message.Audio.MimeType
		item.FileName = "audio"
	case message.Document != nil:
		item.Kind = "document"
		item.FileID = message.Document.FileID
		item.FileName = message.Document.FileName
		item.MimeType = message.Document.MimeType
	}
	return item
}

func storeTGForwardItem(id string, item tgForwardItem) {
	tgForwardMu.Lock()
	defer tgForwardMu.Unlock()
	now := time.Now()
	for key, stored := range tgForwardItems {
		if now.After(stored.ExpiresAt) {
			delete(tgForwardItems, key)
		}
	}
	if len(tgForwardItems) >= 32 {
		tgForwardItems = map[string]tgForwardItem{}
	}
	tgForwardItems[id] = item
}

// claimTGForwardItem marks the stored item of a chat as being processed and
// returns it. found is false for an unknown, foreign or expired item; busy is
// true when an action on it is still running, in which case nothing changes.
func claimTGForwardItem(id string, chatID int64) (item tgForwardItem, found, busy bool) {
	tgForwardMu.Lock()
	defer tgForwardMu.Unlock()
	item, ok := tgForwardItems[id]
	if !ok || item.ChatID != chatID || time.Now().After(item.ExpiresAt) {
		return tgForwardItem{}, false, false
	}
	if item.Running {
		return item, true, true
	}
	item.Running = true
	tgForwardItems[id] = item
	return item, true, false
}

// releaseTGForwardItem ends a claim, so the item can be processed again (with
// another action, for example) until it expires.
func releaseTGForwardItem(id string) {
	tgForwardMu.Lock()
	defer tgForwardMu.Unlock()
	if item, ok := tgForwardItems[id]; ok {
		item.Running = false
		tgForwardItems[id] = item
	}
}

// handleTGForwardCallback runs the action of a pressed forward button in the
// handler of the button press, which holds an ordinary handler slot: the
// action runs inference like a chat message does. An item is processed by one
// action at a time, so pressing a button again while the first press is still
// waiting only gets a notice.
func (b *Bridge) handleTGForwardCallback(ctx context.Context, client *http.Client, callbackID string, chatID int64, data string) {
	parts := strings.SplitN(data, ":", 3)
	if len(parts) != 3 {
		b.tgAnswerCallbackQuery(ctx, client, callbackID, "OK")
		return
	}
	id, action := parts[1], parts[2]
	item, found, busy := claimTGForwardItem(id, chatID)
	switch {
	case !found:
		b.tgAnswerCallbackQuery(ctx, client, callbackID, "OK")
		b.tgSendMessage(ctx, client, chatID, trCtx(ctx, "telegram.forward.expired"))
		return
	case busy:
		b.tgAnswerCallbackQuery(ctx, client, callbackID, trCtx(ctx, "telegram.forward.already_running"))
		return
	}
	b.tgAnswerCallbackQuery(ctx, client, callbackID, "OK")
	defer b.tgEndForwardAction(ctx, client, chatID, id, action)
	reply, err := b.processTGForwardAction(ctx, client, item, action)
	if err != nil {
		reply = trCtx(ctx, "telegram.forward.failed", "error", tgMediaErrorText(ctx, err))
	}
	b.tgReply(ctx, client, chatID, reply)
}

// tgEndForwardAction is deferred by handleTGForwardCallback: it ends the claim
// on the item and, when the action panicked, records the panic and tells the
// user instead of leaving the press unanswered.
func (b *Bridge) tgEndForwardAction(ctx context.Context, client *http.Client, chatID int64, id, action string) {
	releaseTGForwardItem(id)
	recovered := recover()
	if recovered == nil {
		return
	}
	recordSupervisorPanic("telegram-forward-"+action, recovered, debug.Stack())
	b.tgReply(ctx, client, chatID, trCtx(ctx, "telegram.forward.internal_error", "error", fmt.Sprint(recovered)))
}

func (b *Bridge) processTGForwardAction(ctx context.Context, client *http.Client, item tgForwardItem, action string) (string, error) {
	text, err := b.tgForwardText(ctx, client, item)
	if err != nil {
		return "", err
	}
	if action == "vault" {
		return b.saveTGForwardToVault(ctx, text)
	}
	prompt, ok := tgForwardActionPrompt(action, text)
	if !ok {
		return "", fmt.Errorf("unknown forward action %q", action)
	}
	return b.tgChatWithMemory(ctx, item.ChatID, prompt), nil
}

func tgForwardActionPrompt(action, text string) (string, bool) {
	prompts := map[string]string{
		"summary":   "Summarize the following content clearly and preserve important facts:\n\n",
		"translate": "Translate the following content to English; if it is already English, translate it to Hungarian:\n\n",
		"tasks":     "Extract concrete action items, owners when stated, and deadlines from this content:\n\n",
		"explain":   "Explain the following content in plain language, noting uncertainty and missing context:\n\n",
		"reply":     "Draft a concise, context-appropriate reply to the following content:\n\n",
	}
	prefix, ok := prompts[action]
	if !ok {
		return "", false
	}
	return prefix + limitForwardText(text, tgForwardTextLimit), true
}

// tgForwardText is the text an action works on: the caption of a media post,
// which often holds the real message, then the text read from the media. A
// post without any text is an error, so nothing empty is saved or summarized.
func (b *Bridge) tgForwardText(ctx context.Context, client *http.Client, item tgForwardItem) (string, error) {
	text, err := b.extractTGForwardText(ctx, client, item)
	if err != nil {
		return "", err
	}
	if item.Kind != "text" && item.Text != "" {
		text = limitForwardText(item.Text+"\n\n"+text, tgForwardTextLimit)
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New(trCtx(ctx, "telegram.forward.no_text"))
	}
	return text, nil
}

func (b *Bridge) extractTGForwardText(ctx context.Context, client *http.Client, item tgForwardItem) (string, error) {
	switch item.Kind {
	case "text":
		return limitForwardText(item.Text, tgForwardTextLimit), nil
	case "photo":
		return b.tgExtractPhoto(ctx, client, item.FileID, "Extract all text and provide a concise description of this forwarded image.")
	case "voice", "audio":
		name := item.FileName
		if name == "" {
			name = "audio.ogg"
		}
		return b.tgTranscribeAudio(ctx, client, item.FileID, name)
	case "document":
		return b.tgExtractForwardDocument(ctx, client, item)
	default:
		return "", fmt.Errorf("unsupported forwarded media %q", item.Kind)
	}
}

func (b *Bridge) tgExtractForwardDocument(ctx context.Context, client *http.Client, item tgForwardItem) (string, error) {
	lowerName := strings.ToLower(item.FileName)
	lowerMime := strings.ToLower(item.MimeType)
	if !strings.HasPrefix(lowerMime, "text/") &&
		!strings.HasSuffix(lowerName, ".txt") &&
		!strings.HasSuffix(lowerName, ".md") &&
		!strings.HasSuffix(lowerName, ".json") &&
		!strings.HasSuffix(lowerName, ".csv") {
		return "", fmt.Errorf("document must be text, Markdown, JSON, or CSV")
	}
	raw, err := b.tgDownloadFile(ctx, client, item.FileID)
	if err != nil {
		return "", err
	}
	// The download is cut at a byte limit, which may split the last rune.
	raw = trimPartialRune(raw)
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", fmt.Errorf("document is not valid UTF-8 text")
	}
	return limitForwardText(string(raw), tgForwardTextLimit), nil
}

// limitForwardText cuts text to at most limit bytes without splitting a rune.
func limitForwardText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := max(limit, 0)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// trimPartialRune drops an incomplete UTF-8 sequence from the end of raw.
func trimPartialRune(raw []byte) []byte {
	for back := 1; back <= utf8.UTFMax && back <= len(raw); back++ {
		start := len(raw) - back
		if utf8.RuneStart(raw[start]) {
			if !utf8.FullRune(raw[start:]) {
				return raw[:start]
			}
			break
		}
	}
	return raw
}

func (b *Bridge) saveTGForwardToVault(ctx context.Context, text string) (string, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return "", fmt.Errorf("control plane requires --device-ip or --wifi-ip")
	}
	text = limitForwardText(text, tgForwardTextLimit)
	body := b.tgMultipartStream(tgUpload{
		fields:    [][2]string{{"finalize_now", "true"}},
		fileField: "file", fileName: fmt.Sprintf("telegram-forward-%d.txt", time.Now().Unix()),
		src: strings.NewReader(text), size: int64(len(text)),
	})
	code, raw, err := b.tgPostStream(ctx, base, "/kb/upload", "kb.tiiny.local", body)
	if err != nil {
		return "", err
	}
	if code >= http.StatusBadRequest {
		return "", fmt.Errorf("Vault upload HTTP %d: %s", code, strings.TrimSpace(string(raw)))
	}
	return trCtx(ctx, "telegram.forward.saved"), nil
}
