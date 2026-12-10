package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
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

var (
	tgDashboardMu    sync.Mutex
	tgDashboards     = map[int64]tgDashboardState{}
	telegramAPIBase  = "https://api.telegram.org"
	tgStatusInterval = time.Minute
)

func (b *Bridge) startTelegramStatusLoop(ctx context.Context) {
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if len(allowed) == 0 {
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	update := func() {
		text := b.tgDashboardText()
		for chatID := range allowed {
			requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := b.tgUpsertDashboard(requestCtx, client, chatID, text)
			cancel()
			if err != nil && b.cfg.Debug {
				log.Printf("[telegram] dashboard update failed for chat %d: %v", chatID, err)
			}
		}
	}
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
	lastError := strings.TrimSpace(lastErrorLogLine())
	if lastError == "" {
		lastError = tr(lang, "telegram.state.none")
	}
	return strings.Join([]string{
		tr(lang, "telegram.dashboard.title"),
		tr(lang, "telegram.dashboard.device", "count", strconv.Itoa(devices), "transport", transport),
		tr(lang, "telegram.dashboard.model", "model", model, "state", tgStateText(lang, npuBusy, "busy", "ready")),
		tr(lang, "telegram.dashboard.openwebui", "state", tgStateText(lang, owuiUp, "up", "unknown"), "queue", tgStateText(lang, npuBusy, "busy", "free")),
		tr(lang, "telegram.dashboard.tokens", "tokens", fmt.Sprint(usage["total_tokens"]), "requests", fmt.Sprint(usage["requests_total"])),
		tr(lang, "telegram.dashboard.last_error", "error", lastError),
	}, "\n")
}

func (b *Bridge) tgUpsertDashboard(ctx context.Context, client *http.Client, chatID int64, text string) error {
	tgDashboardMu.Lock()
	state, exists := tgDashboards[chatID]
	if exists && state.Text == text {
		tgDashboardMu.Unlock()
		return nil
	}
	tgDashboardMu.Unlock()
	if !exists {
		return b.tgCreateDashboard(ctx, client, chatID, text)
	}
	err := b.tgEditDashboard(ctx, client, chatID, state.MessageID, text)
	if err != nil {
		tgDashboardMu.Lock()
		delete(tgDashboards, chatID)
		tgDashboardMu.Unlock()
		return err
	}
	storeDashboardState(chatID, state.MessageID, text)
	return nil
}

func (b *Bridge) tgCreateDashboard(ctx context.Context, client *http.Client, chatID int64, text string) error {
	messageID, err := b.tgDashboardRequest(ctx, client, "sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": tgDashboardKeyboard(),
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
		"reply_markup": tgDashboardKeyboard(),
	})
	return err
}

func tgDashboardKeyboard() map[string]any {
	lang := i18n.defaultLanguage()
	return map[string]any{"inline_keyboard": [][]tgInlineButton{{
		{Text: tr(lang, "telegram.menu.refresh"), CallbackData: "menu:status"},
		{Text: tr(lang, "telegram.menu.models"), CallbackData: "menu:models"},
		{Text: tr(lang, "telegram.menu.logs"), CallbackData: "menu:logs"},
	}}}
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
	if err := json.Unmarshal(body, &decoded); err != nil {
		return 0, err
	}
	if !decoded.OK || response.StatusCode >= http.StatusBadRequest {
		return 0, fmt.Errorf("Telegram %s failed: %s", method, decoded.Description)
	}
	var result struct {
		MessageID int `json:"message_id"`
	}
	_ = json.Unmarshal(decoded.Result, &result)
	return result.MessageID, nil
}

func storeDashboardState(chatID int64, messageID int, text string) {
	tgDashboardMu.Lock()
	if len(tgDashboards) >= 32 {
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
	tgDashboardMu.Unlock()
}
