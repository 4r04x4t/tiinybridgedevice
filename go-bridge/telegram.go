package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type tgUpdateResponse struct {
	OK     bool       `json:"ok"`
	Result []tgUpdate `json:"result"`
}

type tgUpdate struct {
	UpdateID int64      `json:"update_id"`
	Message  *tgMessage `json:"message"`
}

type tgMessage struct {
	MessageID int64   `json:"message_id"`
	From      *tgUser `json:"from"`
	Chat      tgChat  `json:"chat"`
	Text      string  `json:"text"`
}

type tgUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type tgChat struct {
	ID int64 `json:"id"`
}

func parseAllowedUsers(raw string) map[int64]bool {
	allowed := make(map[int64]bool)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			allowed[id] = true
		}
	}
	return allowed
}

func verifyWebhookSecret(expected, actual string) bool {
	if expected == "" || len(expected) != len(actual) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

func (b *Bridge) handleTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	if b.cfg.TGToken == "" || !verifyWebhookSecret(b.cfg.TGWebhookSecret, r.Header.Get("X-Telegram-Bot-Api-Secret-Token")) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(normalizeErrorBytes(http.StatusUnauthorized, []byte(`{"error":"unauthorized","message":"Invalid or missing webhook secret"}`)))
		return
	}

	var u tgUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte("Invalid JSON: "+err.Error())))
		return
	}

	if u.Message == nil || strings.TrimSpace(u.Message.Text) == "" {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	userID := int64(0)
	if u.Message.From != nil {
		userID = u.Message.From.ID
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if !allowed[userID] {
		if b.cfg.Debug {
			log.Printf("[telegram] webhook blocked unauthorized user_id=%d", userID)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	go func(msg *tgMessage) {
		ctx, cancel := context.WithTimeout(context.Background(), b.cfg.Timeout)
		defer cancel()
		tgClient := &http.Client{Timeout: 45 * time.Second}
		b.handleTGMessage(ctx, tgClient, msg)
	}(u.Message)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *Bridge) startTelegramBot(ctx context.Context) {
	if b.cfg.TGToken == "" {
		return
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if len(allowed) == 0 {
		log.Println("[telegram] WARNING: --tg-allowed-users is empty; bot will ignore all users until IDs are configured!")
	} else {
		log.Printf("[telegram] bot started (allowed_users=%d, default_model=%q)", len(allowed), b.cfg.TGModel)
	}

	tgClient := &http.Client{Timeout: 45 * time.Second}
	var offset int64

	for {
		select {
		case <-ctx.Done():
			log.Println("[telegram] bot stopped.")
			return
		default:
		}

		updates, err := b.tgGetUpdates(ctx, tgClient, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if b.cfg.Debug {
				log.Printf("[telegram] poll error: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}

		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			if u.Message == nil || strings.TrimSpace(u.Message.Text) == "" {
				continue
			}
			userID := int64(0)
			if u.Message.From != nil {
				userID = u.Message.From.ID
			}
			if !allowed[userID] {
				if b.cfg.Debug {
					log.Printf("[telegram] blocked unauthorized user_id=%d", userID)
				}
				continue
			}
			go b.handleTGMessage(ctx, tgClient, u.Message)
		}
	}
}

func (b *Bridge) tgGetUpdates(ctx context.Context, client *http.Client, offset int64) ([]tgUpdate, error) {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/getUpdates?timeout=30&offset=%d", b.cfg.TGToken, offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var parsed tgUpdateResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	if !parsed.OK {
		return nil, fmt.Errorf("telegram API returned ok=false (status %d)", resp.StatusCode)
	}
	return parsed.Result, nil
}

func (b *Bridge) tgSendMessage(ctx context.Context, client *http.Client, chatID int64, text string) {
	const maxLen = 4000
	for len(text) > 0 {
		chunk := text
		if len(chunk) > maxLen {
			chunk = text[:maxLen]
			text = text[maxLen:]
		} else {
			text = ""
		}
		payload, _ := json.Marshal(map[string]any{
			"chat_id": chatID,
			"text":    chunk,
		})
		url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", b.cfg.TGToken)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}
}

func (b *Bridge) handleTGMessage(ctx context.Context, tgClient *http.Client, msg *tgMessage) {
	text := strings.TrimSpace(msg.Text)
	chatID := msg.Chat.ID

	switch {
	case text == "/help" || text == "/menu":
		b.tgSendMessage(ctx, tgClient, chatID, strings.Join([]string{
			"Tiiny Bridge Bot parancsok:",
			"/status - USB & NPU status",
			"/models - Available models",
			"/usage - Cumulative token usage",
			"/load <model_id> - Start model",
			"/unload <model_id> - Stop model",
			"/interrupt - Abort running NPU tasks",
			"/web <query> - Live web search + Tiiny answer",
			"/ask <prompt> - Chat with Tiiny (plain text also works)",
		}, "\n"))

	case text == "/status":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchStatus(ctx))

	case text == "/models":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchModels(ctx))

	case text == "/usage":
		snap := b.tokens.Snapshot()
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf(
			"Token usage:\n- requests: %d\n- prompt_tokens: %d\n- completion_tokens: %d\n- total_tokens: %d\n- trimmed_requests: %d",
			snap["requests_total"], snap["prompt_tokens"], snap["completion_tokens"], snap["total_tokens"], snap["trimmed_requests"],
		))

	case strings.HasPrefix(text, "/load "):
		modelID := strings.TrimSpace(strings.TrimPrefix(text, "/load "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgControlModel(ctx, modelID, "start"))

	case strings.HasPrefix(text, "/unload "):
		modelID := strings.TrimSpace(strings.TrimPrefix(text, "/unload "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgControlModel(ctx, modelID, "stop"))

	case text == "/interrupt":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgInterruptAll(ctx))

	case strings.HasPrefix(text, "/web "):
		query := strings.TrimSpace(strings.TrimPrefix(text, "/web "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgWebChat(ctx, query))

	case strings.HasPrefix(text, "/ask "):
		prompt := strings.TrimSpace(strings.TrimPrefix(text, "/ask "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgChat(ctx, prompt))

	default:
		if strings.HasPrefix(text, "/") {
			b.tgSendMessage(ctx, tgClient, chatID, "Ismeretlen parancs. Írd be: /help")
			return
		}
		b.tgSendMessage(ctx, tgClient, chatID, b.tgChat(ctx, text))
	}
}

func (b *Bridge) tgCallTiiny(ctx context.Context, method, path, hostHeader string, body []byte) (int, []byte, error) {
	base := b.openaiURL
	if b.deviceURL != nil {
		base = b.deviceURL
	}
	targetURL := joinUpstreamURL(base, path, "")
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return 0, nil, err
	}
	if hostHeader != "" {
		req.Host = hostHeader
	} else {
		req.Host = base.Host
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.cfg.TiinyAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.TiinyAPIKey)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (b *Bridge) tgFetchStatus(ctx context.Context) string {
	code, _, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
	if err != nil {
		return "Tiiny USB nem elérhető: " + err.Error()
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("Tiiny USB: elérhető (HTTP %d)", code))

	if b.deviceURL != nil {
		npuCode, npuRaw, npuErr := b.tgCallTiiny(ctx, http.MethodGet, "/api/v1/npu/status", b.deviceURL.Host, nil)
		if npuErr == nil && npuCode < 400 {
			lines = append(lines, "NPU státusz: "+strings.TrimSpace(string(npuRaw)))
		}
	}
	return strings.Join(lines, "\n")
}

func (b *Bridge) tgFetchModels(ctx context.Context) string {
	code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
	if err != nil {
		return "Hiba a modellek lekérésekor: " + err.Error()
	}
	if code >= 400 {
		return fmt.Sprintf("HTTP %d: %s", code, string(raw))
	}
	norm, err := normalizeModelsBytes(raw)
	if err != nil {
		return string(raw)
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(norm, &parsed); err != nil || len(parsed.Data) == 0 {
		return "Nincs elérhető modell."
	}
	var ids []string
	for _, m := range parsed.Data {
		ids = append(ids, "- "+m.ID)
	}
	return "Elérhető modellek:\n" + strings.Join(ids, "\n")
}

func (b *Bridge) tgControlModel(ctx context.Context, modelID, action string) string {
	if b.deviceURL == nil {
		return "A modell indításhoz/leállításhoz állítsd be a --device-ip opciót a bridge-en."
	}
	if modelID == "" {
		return "Adj meg egy modell ID-t!"
	}
	path := fmt.Sprintf("/api/v1/models/%s/%s", modelID, action)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, path, b.deviceURL.Host, []byte("{}"))
	if err != nil {
		return "Hiba: " + err.Error()
	}
	return fmt.Sprintf("%s %s -> HTTP %d\n%s", action, modelID, code, strings.TrimSpace(string(raw)))
}

func (b *Bridge) tgPickModel(ctx context.Context) string {
	if b.cfg.TGModel != "" {
		return b.cfg.TGModel
	}
	_, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
	if err != nil {
		return ""
	}
	norm, err := normalizeModelsBytes(raw)
	if err != nil {
		return ""
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(norm, &parsed); err == nil && len(parsed.Data) > 0 {
		return parsed.Data[0].ID
	}
	return ""
}

func (b *Bridge) tgChat(ctx context.Context, prompt string) string {
	model := b.tgPickModel(ctx)
	if model == "" {
		return "Nem található aktív modell a Tiiny-n (ellenőrizd a /models parancsot vagy a --tg-model opciót)."
	}
	reqBody, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	})
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/chat/completions", b.openaiURL.Host, reqBody)
	if err != nil {
		return "Tiiny hiba: " + err.Error()
	}
	if code >= 400 {
		return fmt.Sprintf("HTTP %d: %s", code, string(raw))
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Choices) == 0 {
		return "Érvénytelen válasz a modelltől."
	}
	return resp.Choices[0].Message.Content
}

func (b *Bridge) tgInterruptAll(ctx context.Context) string {
	base := b.activeDeviceURL()
	if base == nil {
		return "Az interrupt parancshoz állítsd be a --device-ip vagy --wifi-ip opciót."
	}
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/api/v1/models/interrupt_all", base.Host, []byte("{}"))
	if err != nil {
		return "Interrupt hiba: " + err.Error()
	}
	return fmt.Sprintf("interrupt_all -> HTTP %d\n%s", code, strings.TrimSpace(string(raw)))
}

func (b *Bridge) tgWebChat(ctx context.Context, query string) string {
	results, err := webSearchDDG(ctx, query)
	if err != nil {
		return "Webes keresési hiba: " + err.Error()
	}
	prompt := fmt.Sprintf("Kérdés: %s\n\nFriss webes találatok:\n%s\n\nVálaszolj röviden és pontosan a fenti találatok alapján (ha kell, hivatkozz az URL-re):", query, results)
	return b.tgChat(ctx, prompt)
}

