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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type tgDashboardState struct {
	MessageID int
	Text      string
	UpdatedAt time.Time
}

// The message ids of the pinned dashboards are kept in the private state
// directory, so a restart edits the pinned message instead of posting and
// pinning a new one. Only the ids are stored, and only when one changes: the
// text changes every minute and must not wear out the router's flash.
const (
	tgDashboardStateFile     = "telegram-dashboard.json"
	tgMaxDashboardStateBytes = 16 << 10
	tgMaxDashboards          = 32
)

var (
	tgDashboardMu      sync.Mutex
	tgDashboards       = map[int64]tgDashboardState{}
	tgDashboardsLoaded bool
	telegramAPIBase    = "https://api.telegram.org"
	tgStatusInterval   = time.Minute
)

// loadDashboardsLocked reads the stored message ids once per process.
func loadDashboardsLocked() {
	if tgDashboardsLoaded {
		return
	}
	tgDashboardsLoaded = true
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return
	}
	file, err := os.Open(filepath.Join(dir, tgDashboardStateFile))
	if err != nil {
		return
	}
	defer file.Close()
	var stored map[int64]int
	if json.NewDecoder(io.LimitReader(file, tgMaxDashboardStateBytes)).Decode(&stored) != nil {
		return
	}
	for chatID, messageID := range stored {
		if _, known := tgDashboards[chatID]; known || messageID <= 0 || len(tgDashboards) >= tgMaxDashboards {
			continue
		}
		tgDashboards[chatID] = tgDashboardState{MessageID: messageID}
	}
}

// saveDashboardsLocked stores the message ids. A failure only costs the
// restart behaviour, so it is logged and the bot carries on.
func saveDashboardsLocked() {
	ids := make(map[int64]int, len(tgDashboards))
	for chatID, state := range tgDashboards {
		ids[chatID] = state.MessageID
	}
	raw, err := json.Marshal(ids)
	if err == nil {
		err = writePrivateStateAtomic(tgDashboardStateFile, raw)
	}
	if err != nil {
		log.Printf("[telegram] dashboard state was not saved: %v", err)
	}
}

func dashboardState(chatID int64) (tgDashboardState, bool) {
	tgDashboardMu.Lock()
	defer tgDashboardMu.Unlock()
	loadDashboardsLocked()
	state, exists := tgDashboards[chatID]
	return state, exists
}

func forgetDashboard(chatID int64) {
	tgDashboardMu.Lock()
	defer tgDashboardMu.Unlock()
	loadDashboardsLocked()
	delete(tgDashboards, chatID)
	saveDashboardsLocked()
}

// tgDashboardUnchanged reports that the message already shows this text, as
// after a restart, when the last text is not known.
func tgDashboardUnchanged(err error) bool {
	return tgDashboardRefusal(err, "message is not modified")
}

// tgDashboardGone reports that Telegram no longer has the message (the user
// deleted it or cleared the chat), which is the only reason to post a new one.
func tgDashboardGone(err error) bool {
	return tgDashboardRefusal(err, "message to edit not found", "message_id_invalid", "message can't be edited")
}

func tgDashboardRefusal(err error, reasons ...string) bool {
	var refused *tgAPIError
	if !errors.As(err, &refused) || refused.status != http.StatusBadRequest {
		return false
	}
	description := strings.ToLower(refused.description)
	for _, reason := range reasons {
		if strings.Contains(description, reason) {
			return true
		}
	}
	return false
}

func (b *Bridge) startTelegramStatusLoop(ctx context.Context) {
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if len(allowed) == 0 {
		return
	}
	client := newTelegramHTTPClient()
	update := func() { b.tgRefreshDashboards(ctx, client) }
	update()
	ticker := time.NewTicker(tgStatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
}

// tgRefreshDashboards brings the pinned dashboard of every allowed user up to
// date. Logs are admin-only, so only an admin's dashboard has the last error
// log line and the Logs button.
func (b *Bridge) tgRefreshDashboards(ctx context.Context, client *http.Client) {
	text := b.tgDashboardText()
	adminText := text + "\n" + b.tgDashboardLastError()
	for chatID := range parseAllowedUsers(b.cfg.TGAllowedUsers) {
		chatText := text
		if b.tgIsAdminUser(chatID) {
			chatText = adminText
		}
		requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := b.tgUpsertDashboard(requestCtx, client, chatID, chatText)
		cancel()
		if err != nil && b.cfg.Debug {
			log.Printf("[telegram] dashboard update failed for chat %d: %v", chatID, err)
		}
	}
}

// tgDashboardText is the part of the dashboard every allowed user may see.
func (b *Bridge) tgDashboardText() string {
	b.state.mu.RLock()
	transport := b.state.activeTransport
	devices := len(b.state.devices)
	npuBusy := b.state.npuBusy
	health := b.state.watchdog
	b.state.mu.RUnlock()
	b.owuiMu.Lock()
	owuiUp := time.Now().Before(b.owuiKnownUp)
	b.owuiMu.Unlock()
	usage := b.tokens.Snapshot()
	model := strings.TrimSpace(health.PinnedModel)
	if model == "" {
		model = strings.TrimSpace(b.cfg.TGModel)
	}
	// The pinned dashboard is shared by every allowed chat, so it uses the
	// bridge default language.
	lang := i18n.defaultLanguage()
	if model == "" {
		model = tr(lang, "telegram.state.unknown")
	}
	return strings.Join([]string{
		tr(lang, "telegram.dashboard.title"),
		tr(lang, "telegram.dashboard.device", "count", strconv.Itoa(devices), "transport", transport),
		tr(lang, "telegram.dashboard.model", "model", model, "state", tgStateText(lang, npuBusy, "busy", "ready")),
		tr(lang, "telegram.dashboard.openwebui", "state", tgStateText(lang, owuiUp, "up", "unknown"), "queue", tgStateText(lang, npuBusy, "busy", "free")),
		tr(lang, "telegram.dashboard.tokens", "tokens", fmt.Sprint(usage["total_tokens"]), "requests", fmt.Sprint(usage["requests_total"])),
	}, "\n")
}

// tgDashboardLastError is the dashboard line with the last error of the
// bridge log, for admin chats only.
func (b *Bridge) tgDashboardLastError() string {
	lang := i18n.defaultLanguage()
	lastError := strings.TrimSpace(lastErrorLogLine())
	if lastError == "" {
		lastError = tr(lang, "telegram.state.none")
	}
	return tr(lang, "telegram.dashboard.last_error", "error", lastError)
}

// tgUpsertDashboard brings the pinned dashboard of a chat up to date. The
// message is created once and then edited. A failed edit keeps the stored
// message, so a network error or a rate limit is simply retried on the next
// tick; a new message is posted only when Telegram says the old one is gone.
func (b *Bridge) tgUpsertDashboard(ctx context.Context, client *http.Client, chatID int64, text string) error {
	state, exists := dashboardState(chatID)
	if exists && state.Text == text {
		return nil
	}
	if !exists {
		return b.tgCreateDashboard(ctx, client, chatID, text)
	}
	err := b.tgEditDashboard(ctx, client, chatID, state.MessageID, text)
	switch {
	case err == nil || tgDashboardUnchanged(err):
		storeDashboardState(chatID, state.MessageID, text)
		return nil
	case tgDashboardGone(err):
		forgetDashboard(chatID)
		return b.tgCreateDashboard(ctx, client, chatID, text)
	default:
		return err
	}
}

func (b *Bridge) tgCreateDashboard(ctx context.Context, client *http.Client, chatID int64, text string) error {
	messageID, err := b.tgDashboardRequest(ctx, client, "sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": tgDashboardKeyboard(b.tgIsAdminUser(chatID)),
	})
	if err != nil {
		return err
	}
	_, _ = b.tgDashboardRequest(ctx, client, "pinChatMessage", map[string]any{
		"chat_id":              chatID,
		"message_id":           messageID,
		"disable_notification": true,
	})
	storeDashboardState(chatID, messageID, text)
	return nil
}

func (b *Bridge) tgEditDashboard(ctx context.Context, client *http.Client, chatID int64, messageID int, text string) error {
	_, err := b.tgDashboardRequest(ctx, client, "editMessageText", map[string]any{
		"chat_id":      chatID,
		"message_id":   messageID,
		"text":         text,
		"reply_markup": tgDashboardKeyboard(b.tgIsAdminUser(chatID)),
	})
	return err
}

// tgDashboardKeyboard is the button row under the dashboard. The Logs button
// is for admin chats: its action is admin-only.
func tgDashboardKeyboard(admin bool) map[string]any {
	lang := i18n.defaultLanguage()
	row := []tgInlineButton{
		{Text: tr(lang, "telegram.menu.refresh"), CallbackData: "menu:status"},
		{Text: tr(lang, "telegram.menu.models"), CallbackData: "menu:models"},
	}
	if admin {
		row = append(row, tgInlineButton{Text: tr(lang, "telegram.menu.logs"), CallbackData: "menu:logs"})
	}
	return map[string]any{"inline_keyboard": [][]tgInlineButton{row}}
}

func (b *Bridge) tgDashboardRequest(ctx context.Context, client *http.Client, method string, payload any) (int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(telegramAPIBase, "/")+"/bot"+b.cfg.TGToken+"/"+method, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 256*1024))
	if err != nil {
		return 0, err
	}
	var decoded struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	parseErr := json.Unmarshal(body, &decoded)
	if response.StatusCode >= http.StatusBadRequest || (parseErr == nil && !decoded.OK) {
		return 0, &tgAPIError{method: method, status: response.StatusCode, description: decoded.Description}
	}
	if parseErr != nil {
		return 0, parseErr
	}
	var result struct {
		MessageID int `json:"message_id"`
	}
	_ = json.Unmarshal(decoded.Result, &result)
	return result.MessageID, nil
}

// storeDashboardState records the dashboard of a chat. The file is written only
// when a message id changes, not for a new text.
func storeDashboardState(chatID int64, messageID int, text string) {
	tgDashboardMu.Lock()
	defer tgDashboardMu.Unlock()
	loadDashboardsLocked()
	previous, known := tgDashboards[chatID]
	if !known && len(tgDashboards) >= tgMaxDashboards {
		var oldestID int64
		var oldest time.Time
		for id, state := range tgDashboards {
			if oldest.IsZero() || state.UpdatedAt.Before(oldest) {
				oldestID, oldest = id, state.UpdatedAt
			}
		}
		delete(tgDashboards, oldestID)
	}
	tgDashboards[chatID] = tgDashboardState{MessageID: messageID, Text: text, UpdatedAt: time.Now()}
	if !known || previous.MessageID != messageID {
		saveDashboardsLocked()
	}
}
