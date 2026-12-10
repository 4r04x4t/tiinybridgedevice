package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type tgUpdateResponse struct {
	OK     bool       `json:"ok"`
	Result []tgUpdate `json:"result"`
}

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message"`
	CallbackQuery *tgCallbackQuery `json:"callback_query"`
}

type tgMessage struct {
	MessageID     int64           `json:"message_id"`
	From          *tgUser         `json:"from"`
	Chat          tgChat          `json:"chat"`
	Text          string          `json:"text"`
	Caption       string          `json:"caption"`
	Photo         []tgPhotoSize   `json:"photo"`
	Voice         *tgFileObj      `json:"voice"`
	Audio         *tgFileObj      `json:"audio"`
	Document      *tgFileObj      `json:"document"`
	ForwardDate   int64           `json:"forward_date"`
	ForwardFrom   *tgUser         `json:"forward_from"`
	ForwardOrigin json.RawMessage `json:"forward_origin"`
}

type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	FileSize int    `json:"file_size"`
}

type tgFileObj struct {
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type"`
	FileName string `json:"file_name"`
}

type tgUser struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	LanguageCode string `json:"language_code"`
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

// newTelegramHTTPClient builds the client for Telegram Bot API calls made from
// the webhook handler. Tests replace it so that no request leaves the host.
var newTelegramHTTPClient = func() *http.Client {
	return &http.Client{Timeout: 45 * time.Second}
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

	if u.CallbackQuery != nil {
		b.dispatchWebhookCallback(u.CallbackQuery)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if u.Message == nil || !hasTGMessageContent(u.Message) {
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

	msg := u.Message
	b.goSafe("telegram-webhook-message", func() {
		ctx, cancel := context.WithTimeout(context.Background(), b.cfg.Timeout)
		defer cancel()
		tgClient := newTelegramHTTPClient()
		b.handleTGMessage(ctx, tgClient, msg)
	})

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// dispatchWebhookCallback handles inline-button presses in webhook mode with
// the same sender whitelist as the polling loop. Without it every Confirm,
// Cancel and menu button was silently dropped when the bot ran on a webhook.
func (b *Bridge) dispatchWebhookCallback(query *tgCallbackQuery) {
	sender := int64(0)
	if query.From != nil {
		sender = query.From.ID
	}
	if !parseAllowedUsers(b.cfg.TGAllowedUsers)[sender] {
		if b.cfg.Debug {
			log.Printf("[telegram] webhook blocked unauthorized callback user_id=%d", sender)
		}
		return
	}
	b.goSafe("telegram-webhook-callback", func() {
		ctx, cancel := context.WithTimeout(context.Background(), b.cfg.Timeout)
		defer cancel()
		b.handleTGCallbackQuery(ctx, newTelegramHTTPClient(), query)
	})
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
	b.tgSetMyCommands(ctx, tgClient)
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
			if u.CallbackQuery != nil {
				uid := int64(0)
				if u.CallbackQuery.From != nil {
					uid = u.CallbackQuery.From.ID
				}
				if allowed[uid] {
					query := u.CallbackQuery
					b.goSafe("telegram-callback", func() {
						b.handleTGCallbackQuery(ctx, tgClient, query)
					})
				}
				continue
			}
			if u.Message == nil || !hasTGMessageContent(u.Message) {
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
			message := u.Message
			b.goSafe("telegram-message", func() {
				b.handleTGMessage(ctx, tgClient, message)
			})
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

func utf16RuneUnits(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16RuneUnits(r)
	}
	return n
}

func splitTelegramChunks(text string, maxUnits int) []string {
	if maxUnits <= 0 {
		maxUnits = 4000
	}
	var chunks []string
	for len(text) > 0 {
		if utf16Len(text) <= maxUnits {
			chunks = append(chunks, text)
			break
		}
		cutByte := 0
		lastNewline := -1
		units := 0
		for i, r := range text {
			rl := utf16RuneUnits(r)
			if units+rl > maxUnits {
				cutByte = i
				break
			}
			if r == '\n' {
				lastNewline = i + 1
			}
			units += rl
		}
		if cutByte == 0 {
			for i := range text {
				if i > 0 {
					cutByte = i
					break
				}
			}
			if cutByte == 0 {
				cutByte = len(text)
			}
		} else if lastNewline > 0 && lastNewline >= cutByte/2 {
			cutByte = lastNewline
		}
		chunks = append(chunks, text[:cutByte])
		text = text[cutByte:]
	}
	return chunks
}

func (b *Bridge) tgSendMessage(ctx context.Context, client *http.Client, chatID int64, text string) {
	if b.cfg.TGToken == "" || client == nil {
		return
	}
	text = b.scrubOwnSecrets(scrubTelegramURLs(text))
	for _, chunk := range splitTelegramChunks(text, 4000) {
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

func (b *Bridge) sendBridgeAlert(name, message string) {
	if b.bridgeAlertSink != nil {
		b.bridgeAlertSink(name, message)
		return
	}
	if b.cfg.TGToken == "" {
		return
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	b.goSafe("bridge-alert-"+name, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for chatID := range allowed {
			b.tgSendMessage(ctx, b.httpClient, chatID, message)
		}
	})
}

func (b *Bridge) handleTGMessage(ctx context.Context, tgClient *http.Client, msg *tgMessage) {
	chatID := msg.Chat.ID
	ctx = withTGSender(tgLangContext(ctx, msg.From), msg.From)
	if tgIsAdminCommand(msg.Text) && !b.tgAdminAllowed(ctx, chatID) {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.admin_only"))
		return
	}
	if isForwardedTGMessage(msg) {
		b.handleTGForwardedMessage(ctx, tgClient, msg)
		return
	}
	if len(msg.Photo) > 0 {
		b.tgHandlePhoto(ctx, tgClient, chatID, msg.Photo[len(msg.Photo)-1].FileID, msg.Caption)
		return
	}
	if msg.Voice != nil {
		b.tgHandleAudio(ctx, tgClient, chatID, msg.Voice.FileID, "voice.ogg")
		return
	}
	if msg.Audio != nil {
		b.tgHandleAudio(ctx, tgClient, chatID, msg.Audio.FileID, "audio.mp3")
		return
	}

	text := strings.TrimSpace(msg.Text)
	switch {
	case text == "/menu":
		b.tgSendMenu(ctx, tgClient, chatID)

	case text == "/help":
		b.tgSendMessage(ctx, tgClient, chatID, tgHelpText(ctx))

	case text == "/status":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchStatus(ctx))

	case text == "/models":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchModels(ctx))

	case text == "/usage":
		snap := b.tokens.Snapshot()
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf(
			trCtx(ctx, "telegram.usage_stats_title")+"\n- requests: %d\n- prompt_tokens: %d\n- completion_tokens: %d\n- total_tokens: %d\n- trimmed_requests: %d",
			snap["requests_total"], snap["prompt_tokens"], snap["completion_tokens"], snap["total_tokens"], snap["trimmed_requests"],
		))

	case strings.HasPrefix(text, "/load "):
		modelID := strings.TrimSpace(strings.TrimPrefix(text, "/load "))
		b.ensureModelRunning(ctx, modelID)
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.model_ready", "model", modelID))

	case strings.HasPrefix(text, "/unload "):
		modelID := strings.TrimSpace(strings.TrimPrefix(text, "/unload "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgControlModel(ctx, modelID, "stop"))

	case strings.HasPrefix(text, "/wifi_connect "):
		b.tgHandleWifiConnect(ctx, tgClient, chatID, msg.MessageID, strings.TrimSpace(strings.TrimPrefix(text, "/wifi_connect ")))

	case text == "/route" || strings.HasPrefix(text, "/route "):
		b.handleTGRouteCommand(ctx, tgClient, chatID, text)

	case tgNeedsConfirmation(text):
		canonical, _ := tgConfirmationFor(text)
		b.tgRequestConfirm(ctx, tgClient, chatID, canonical)

	case text == "/interrupt":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgInterruptAll(ctx))

	case strings.HasPrefix(text, "/vault "):
		q := strings.TrimSpace(strings.TrimPrefix(text, "/vault "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgVaultQuery(ctx, q))

	case strings.HasPrefix(text, "/img "):
		p := strings.TrimSpace(strings.TrimPrefix(text, "/img "))
		b.tgGenerateImage(ctx, tgClient, chatID, p)

	case strings.HasPrefix(text, "/tts "):
		t := strings.TrimSpace(strings.TrimPrefix(text, "/tts "))
		b.tgGenerateTTS(ctx, tgClient, chatID, t)

	case strings.HasPrefix(text, "/hf_pull "):
		m := strings.TrimSpace(strings.TrimPrefix(text, "/hf_pull "))
		b.tgPullHFOllamaAsync(ctx, tgClient, chatID, m)

	case strings.HasPrefix(text, "/web "):
		query := strings.TrimSpace(strings.TrimPrefix(text, "/web "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgWebChat(ctx, query))

	case strings.HasPrefix(text, "/ask "):
		prompt := strings.TrimSpace(strings.TrimPrefix(text, "/ask "))
		b.tgSendMessage(ctx, tgClient, chatID, b.tgChat(ctx, prompt))

	default:
		if strings.HasPrefix(text, "/") {
			if reply, handled := b.handleTGExtendedCommand(ctx, tgClient, chatID, text); handled {
				b.tgSendMessage(ctx, tgClient, chatID, reply)
				return
			}
			if reply, handled := b.handleTGAdminCommand(ctx, text); handled {
				b.tgSendMessage(ctx, tgClient, chatID, reply)
				return
			}
			b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.unknown_command"))
			return
		}
		b.tgSendMessage(ctx, tgClient, chatID, b.tgChatWithMemory(ctx, chatID, text))
	}
}

func (b *Bridge) tgCallTiiny(ctx context.Context, method, path, hostHeader string, body []byte) (int, []byte, error) {
	base := b.openaiURL
	if active := b.activeDeviceURL(); active != nil {
		base = active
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
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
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
		return trCtx(ctx, "telegram.device_unreachable", "error", err.Error())
	}
	var lines []string
	lines = append(lines, trCtx(ctx, "telegram.device_reachable", "code", strconv.Itoa(code)))

	if b.deviceURL != nil {
		npuCode, npuRaw, npuErr := b.tgCallTiiny(ctx, http.MethodGet, "/api/v1/npu/status", b.deviceURL.Host, nil)
		if npuErr == nil && npuCode < 400 {
			lines = append(lines, trCtx(ctx, "telegram.npu_status", "status", strings.TrimSpace(string(npuRaw))))
		}
	}
	return strings.Join(lines, "\n")
}

func (b *Bridge) tgFetchModels(ctx context.Context) string {
	code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
	if err != nil {
		return trCtx(ctx, "telegram.models_error", "error", err.Error())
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
		return trCtx(ctx, "telegram.no_models")
	}
	var ids []string
	for _, m := range parsed.Data {
		ids = append(ids, "- "+m.ID)
	}
	return trCtx(ctx, "telegram.models_title") + "\n" + strings.Join(ids, "\n")
}

func (b *Bridge) tgControlModel(ctx context.Context, modelID, action string) string {
	if b.deviceURL == nil {
		return trCtx(ctx, "telegram.control_needs_device")
	}
	if modelID == "" {
		return trCtx(ctx, "telegram.model_id_required")
	}
	path := fmt.Sprintf("/api/v1/models/%s/%s", modelID, action)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, path, b.deviceURL.Host, []byte("{}"))
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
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
		return trCtx(ctx, "telegram.no_active_model")
	}
	reqBody, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tiiny-Client", "telegram")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	if rec.Code >= 400 {
		return fmt.Sprintf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Choices) == 0 {
		return trCtx(ctx, "telegram.invalid_model_response")
	}
	return resp.Choices[0].Message.Content
}

func (b *Bridge) tgInterruptAll(ctx context.Context) string {
	base := b.activeDeviceURL()
	if base == nil {
		return trCtx(ctx, "telegram.interrupt_needs_device")
	}
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/api/v1/models/interrupt_all", base.Host, []byte("{}"))
	if err != nil {
		return trCtx(ctx, "telegram.interrupt_error", "error", err.Error())
	}
	return fmt.Sprintf("interrupt_all -> HTTP %d\n%s", code, strings.TrimSpace(string(raw)))
}

func (b *Bridge) tgWebChat(ctx context.Context, query string) string {
	results, err := webSearchDDG(ctx, query)
	if err != nil {
		return trCtx(ctx, "telegram.web_search_error", "error", err.Error())
	}
	prompt := trCtx(ctx, "telegram.web_prompt", "query", query, "results", results)
	return b.tgChat(ctx, prompt)
}

func (b *Bridge) tgVaultQuery(ctx context.Context, q string) string {
	if q == "" {
		return tgUsage(ctx, "/vault <question>")
	}
	code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/kb/query?question="+url.QueryEscape(q), "kb.tiiny.local", nil)
	if err != nil || code >= 400 {
		return trCtx(ctx, "telegram.vault_error", "code", strconv.Itoa(code), "error", tgErrText(err), "detail", strings.TrimSpace(string(raw)))
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if ans, ok := parsed["answer"].(string); ok && ans != "" {
			return ans
		}
	}
	return strings.TrimSpace(string(raw))
}

func (b *Bridge) tgDownloadFile(ctx context.Context, tgClient *http.Client, fileID string) ([]byte, error) {
	u := fmt.Sprintf("https://api.telegram.org/bot%s/getFile?file_id=%s", b.cfg.TGToken, url.QueryEscape(fileID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := tgClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var gf struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&gf); err != nil || !gf.OK || gf.Result.FilePath == "" {
		return nil, fmt.Errorf("telegram getFile failed")
	}
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", b.cfg.TGToken, gf.Result.FilePath), nil)
	if err != nil {
		return nil, err
	}
	dlResp, err := tgClient.Do(dlReq)
	if err != nil {
		return nil, err
	}
	defer dlResp.Body.Close()
	return io.ReadAll(io.LimitReader(dlResp.Body, 8*1024*1024))
}

func (b *Bridge) tgHandlePhoto(ctx context.Context, tgClient *http.Client, chatID int64, fileID, caption string) {
	text, err := b.tgExtractPhoto(ctx, tgClient, fileID, caption)
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, err.Error())
		return
	}
	b.tgSendMessage(ctx, tgClient, chatID, text)
}

func (b *Bridge) tgHandleAudio(ctx context.Context, tgClient *http.Client, chatID int64, fileID, filename string) {
	text, err := b.tgTranscribeAudio(ctx, tgClient, fileID, filename)
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, err.Error())
		return
	}
	b.tgSendMessage(ctx, tgClient, chatID, text)
}

func (b *Bridge) tgTranscribeAudio(ctx context.Context, tgClient *http.Client, fileID, filename string) (string, error) {
	audBytes, err := b.tgDownloadFile(ctx, tgClient, fileID)
	if err != nil {
		return "", fmt.Errorf("audio download error: %w", err)
	}
	asrModel := b.pickInstalledModelByType(ctx, "asr")
	if asrModel == "" {
		return "", fmt.Errorf("no ASR model installed on Tiiny")
	}
	b.ensureModelRunning(ctx, asrModel)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", asrModel)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(audBytes)
	_ = mw.Close()

	base := b.openaiURL
	if active := b.activeDeviceURL(); active != nil {
		base = active
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, "/v1/audio/transcriptions", ""), &buf)
	if err != nil {
		return "", fmt.Errorf("ASR request error: %w", err)
	}
	req.Host = b.openaiURL.Host
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ASR error: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &out) == nil && out.Text != "" {
		return out.Text, nil
	}
	return strings.TrimSpace(string(raw)), nil
}

func (b *Bridge) tgExtractPhoto(ctx context.Context, tgClient *http.Client, fileID, prompt string) (string, error) {
	imgBytes, err := b.tgDownloadFile(ctx, tgClient, fileID)
	if err != nil {
		return "", fmt.Errorf("photo download error: %w", err)
	}
	ocrModel := b.pickInstalledModelByType(ctx, "image-text-to-text", "image-to-text")
	if ocrModel == "" {
		return "", fmt.Errorf("no vision/OCR model installed on Tiiny")
	}
	b.ensureModelRunning(ctx, ocrModel)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "Extract all text from this image accurately, or describe it concisely."
	}
	dataURI := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(imgBytes)
	body, _ := json.Marshal(map[string]any{
		"model": ocrModel,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": prompt},
				{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
			},
		}},
		"stream": false,
	})
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/chat/completions", b.openaiURL.Host, body)
	if err != nil || code >= http.StatusBadRequest {
		return "", fmt.Errorf("OCR error (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw)))
	}
	var output struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &output) == nil && len(output.Choices) > 0 {
		return output.Choices[0].Message.Content, nil
	}
	return strings.TrimSpace(string(raw)), nil
}

func (b *Bridge) tgGenerateImage(ctx context.Context, tgClient *http.Client, chatID int64, prompt string) {
	imgModel := b.pickInstalledModelByType(ctx, "text-to-image")
	if imgModel == "" {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.no_image_model"))
		return
	}
	b.ensureModelRunning(ctx, imgModel)
	body, _ := json.Marshal(map[string]any{
		"model": imgModel, "prompt": prompt, "size": "512x512", "response_format": "b64_json",
	})
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/images/generations", b.openaiURL.Host, body)
	if err != nil || code >= 400 {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_error", "code", strconv.Itoa(code), "error", tgErrText(err), "detail", strings.TrimSpace(string(raw))))
		return
	}
	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Data) == 0 || out.Data[0].B64JSON == "" {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_response", "detail", string(raw)))
		return
	}
	pngBytes, err := base64.StdEncoding.DecodeString(out.Data[0].B64JSON)
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_decode_error", "error", err.Error()))
		return
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	_ = mw.WriteField("caption", prompt)
	fw, _ := mw.CreateFormFile("photo", "tiiny.png")
	_, _ = fw.Write(pngBytes)
	_ = mw.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/sendPhoto", b.cfg.TGToken), &buf)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := tgClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) tgGenerateTTS(ctx context.Context, tgClient *http.Client, chatID int64, text string) {
	if text == "" {
		b.tgSendMessage(ctx, tgClient, chatID, tgUsage(ctx, "/tts <text>"))
		return
	}
	ttsModel := b.pickInstalledModelByType(ctx, "text-to-speech", "tts")
	if ttsModel == "" {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.no_tts_model"))
		return
	}
	b.ensureModelRunning(ctx, ttsModel)
	ttsPayload := map[string]any{"model": ttsModel, "input": text}
	if !isBaseTTSModel(ttsModel) {
		ttsPayload["voice"] = "alloy"
	}
	body, _ := json.Marshal(ttsPayload)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/audio/speech", b.openaiURL.Host, body)
	if err != nil || code >= 400 {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.tts_error", "code", strconv.Itoa(code), "error", tgErrText(err), "detail", strings.TrimSpace(string(raw))))
		return
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	fw, _ := mw.CreateFormFile("audio", "speech.wav")
	_, _ = fw.Write(raw)
	_ = mw.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/sendAudio", b.cfg.TGToken), &buf)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := tgClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) handleTGAdminCommand(ctx context.Context, text string) (string, bool) {
	switch {
	case text == "/about" || text == "/donate":
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("tiiny-bridge %s\nRepo: %s\n\n%s\n", bridgeVersion, projectRepoURL, trCtx(ctx, "telegram.about_support")))
		for _, d := range donationAddresses {
			sb.WriteString(fmt.Sprintf("- %s: `%s`\n", d.Network, d.Address))
		}
		return sb.String(), true
	case text == "/health":
		b.state.mu.RLock()
		usbOK, wifiOK, busy, devIP := b.state.usbReachable, b.state.wifiReachable, b.state.npuBusy, b.cfg.DeviceIP
		b.state.mu.RUnlock()
		return fmt.Sprintf("usb=%v (%s) wifi=%v token=%v npu_busy=%v idle_unload=%dm offline=%v dyndns=%s",
			usbOK, devIP, wifiOK, b.auth.Get() != "", busy, b.cfg.IdleUnloadMinutes, b.cfg.OfflineMode, b.cfg.DynDNSDomain), true
	case text == "/selftest":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/selftest", nil), true
	case text == "/logs":
		lines := globalLogBuf.Snapshot()
		if len(lines) > 15 {
			lines = lines[len(lines)-15:]
		}
		return strings.Join(lines, "\n"), true
	case text == "/router":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/info", nil), true
	case text == "/devices":
		devs := b.discoverTiinyDevices(ctx)
		out, _ := json.MarshalIndent(devs, "", "  ")
		return string(out), true
	case strings.HasPrefix(text, "/use_device "):
		ip := strings.TrimSpace(strings.TrimPrefix(text, "/use_device "))
		if err := b.applyDiscoveredDevice(ip, "usb"); err != nil {
			return trCtx(ctx, "telegram.select_error", "error", err.Error()), true
		}
		return trCtx(ctx, "telegram.device_switched", "ip", ip), true
	case text == "/npu":
		return b.tgTiinyGet(ctx, "/api/v1/npu/status", ""), true
	case text == "/sysstatus":
		return b.tgTiinyGet(ctx, "/api/v1/sys/status", ""), true
	case text == "/hf_models":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/ollama/models", nil), true
	case strings.HasPrefix(text, "/hf_del "):
		m := strings.TrimSpace(strings.TrimPrefix(text, "/hf_del "))
		return b.tgLocalJSON(ctx, http.MethodDelete, "/router/hf/ollama/delete", map[string]string{"name": m}), true
	case strings.HasPrefix(text, "/hf_ask "):
		parts := strings.Fields(strings.TrimSpace(strings.TrimPrefix(text, "/hf_ask ")))
		if len(parts) < 2 {
			return tgUsage(ctx, "/hf_ask <hf.co/model> <prompt>"), true
		}
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/hf/ollama/chat", map[string]any{
			"model": parts[0], "messages": []map[string]string{{"role": "user", "content": strings.Join(parts[1:], " ")}}, "stream": false,
		}), true
	case strings.HasPrefix(text, "/client_config "):
		parts := strings.Fields(strings.TrimSpace(strings.TrimPrefix(text, "/client_config ")))
		if len(parts) < 1 {
			return tgUsage(ctx, "/client_config <codex|claude|opencode> [model]"), true
		}
		q := "?client=" + url.QueryEscape(parts[0])
		if len(parts) > 1 {
			q += "&model=" + url.QueryEscape(parts[1])
		}
		raw := b.tgLocalJSON(ctx, http.MethodGet, "/router/client-config"+q, nil)
		return redactTelegramSecrets(raw) + "\n" + trCtx(ctx, "telegram.secrets_omitted_note"), true
	case text == "/power":
		return b.tgTiinyGet(ctx, "/api/v1/sys/ac_power/", ""), true
	case text == "/power on" || text == "/power off":
		on := strings.HasSuffix(text, " on")
		return b.tgTiinyPost(ctx, "/api/v1/sys/ac_power/", "", map[string]bool{"ac_power": on, "enabled": on}), true
	case text == "/running":
		return b.tgTiinyGet(ctx, "/api/v1/models/running", ""), true
	case text == "/sysinfo":
		return b.tgTiinyGet(ctx, "/api/v1/sys/storage", "") + "\n" + b.tgTiinyGet(ctx, "/api/v1/sys/performance", ""), true
	case text == "/apps":
		return b.tgTiinyGet(ctx, "/api/v1/apps", "") + "\n" + b.tgTiinyGet(ctx, "/api/v1/webapp/running", ""), true
	case strings.HasPrefix(text, "/webapp_start "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/webapp_start "))
		return b.tgTiinyPost(ctx, "/api/v1/webapp/start", "", map[string]string{"name": name}), true
	case strings.HasPrefix(text, "/webapp_stop "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/webapp_stop "))
		return b.tgTiinyPost(ctx, "/api/v1/webapp/stop", "", map[string]string{"name": name}), true
	case text == "/tiiny_reboot":
		return b.tgTiinyPost(ctx, "/api/v1/sys/reboot/", "", map[string]any{}), true
	case text == "/tiiny_shutdown":
		return b.tgTiinyPost(ctx, "/api/v1/sys/shutdown/", "", map[string]any{}), true
	case text == "/autostart" || strings.HasPrefix(text, "/autostart "):
		arg := strings.TrimSpace(strings.TrimPrefix(text, "/autostart"))
		if arg == "" {
			return trCtx(ctx, "telegram.pinned_model", "model", b.getPinnedModel()), true
		}
		if arg == "off" {
			arg = ""
		}
		b.SetPinnedModel(arg)
		ok, _ := persistPinnedModelInit(arg)
		return fmt.Sprintf("Auto-start=%q persisted=%v", arg, ok), true
	case strings.HasPrefix(text, "/login "):
		pw := strings.TrimSpace(strings.TrimPrefix(text, "/login "))
		c, raw, err := b.loginWithPassword(ctx, pw)
		if err != nil || c >= 400 {
			return trCtx(ctx, "telegram.login_failed", "code", strconv.Itoa(c), "error", tgErrText(err), "detail", strings.TrimSpace(string(raw))), true
		}
		ok, _ := persistInitEnvVars(map[string]string{"TIINY_PASSWORD": pw, "TIINY_API_KEY": b.auth.Get()})
		return fmt.Sprintf("Login OK, token_captured=%v persisted=%v", b.auth.Get() != "", ok), true
	case text == "/vault_files":
		return b.tgTiinyGet(ctx, "/kb/sources/files", "kb.tiiny.local"), true
	case strings.HasPrefix(text, "/embed "):
		inp := strings.TrimSpace(strings.TrimPrefix(text, "/embed "))
		embModel := b.pickInstalledModelByType(ctx, "embedding")
		if embModel == "" {
			return trCtx(ctx, "telegram.no_embedding_model"), true
		}
		return b.tgTiinyPost(ctx, "/v1/embeddings", b.openaiURL.Host, map[string]string{"model": embModel, "input": inp}), true
	case text == "/wifi_status":
		return b.tgTiinyGet(ctx, "/api/v1/sys/wifi/connection_status", "wifi.api.tiiny"), true
	case text == "/wifi_scan":
		return b.tgTiinyGet(ctx, "/api/v1/sys/wifi/wifi_list", "wifi.api.tiiny"), true
	case strings.HasPrefix(text, "/wifi_connect "):
		parts := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(text, "/wifi_connect ")), "|", 2)
		if len(parts) != 2 {
			return tgUsage(ctx, "/wifi_connect <ssid>|<password>"), true
		}
		return b.tgTiinyPost(ctx, "/api/v1/sys/wifi/wifi_connect", "wifi.api.tiiny", map[string]string{"wifi_name": parts[0], "password": parts[1]}), true
	case strings.HasPrefix(text, "/router_wifi "):
		arg := strings.TrimSpace(strings.TrimPrefix(text, "/router_wifi "))
		if arg == "on" || arg == "off" {
			return b.tgLocalJSON(ctx, http.MethodPost, "/router/wifi", map[string]bool{"enabled": arg == "on"}), true
		}
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/wifi", nil), true
	case text == "/vpn":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/vpn", nil), true
	case text == "/wg_setup":
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/vpn", map[string]any{"action": "setup_server", "address": "10.66.66.1/24", "listen_port": 51820}), true
	case text == "/wg_peer" || strings.HasPrefix(text, "/wg_peer "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/wg_peer"))
		raw := b.tgLocalJSON(ctx, http.MethodPost, "/router/vpn", map[string]any{"action": "add_peer", "peer_name": name})
		return redactWireGuardPeerSecrets(raw), true
	case strings.HasPrefix(text, "/dyndns "):
		f := strings.Fields(strings.TrimPrefix(text, "/dyndns "))
		if len(f) < 3 {
			return tgUsage(ctx, "/dyndns <duckdns|dynv6|off> <domain> <token>"), true
		}
		prov := f[0]
		if prov == "off" {
			prov = ""
		}
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/dyndns", map[string]any{"provider": prov, "domain": f[1], "token": f[2]}), true
	case text == "/settings":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/settings", nil), true
	case strings.HasPrefix(text, "/set "):
		return b.tgApplySetting(ctx, text), true
	case text == "/restart":
		b.goSafe("telegram-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = b.tgRestartSelf()
		})
		return trCtx(ctx, "telegram.restarting"), true
	}
	return "", false
}

func (b *Bridge) tgTiinyGet(ctx context.Context, path, host string) string {
	c, raw, err := b.tgCallTiiny(ctx, http.MethodGet, path, host, nil)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	return fmt.Sprintf("HTTP %d\n%s", c, strings.TrimSpace(string(raw)))
}

func (b *Bridge) tgTiinyPost(ctx context.Context, path, host string, payload any) string {
	rawBody, _ := json.Marshal(payload)
	c, raw, err := b.tgCallTiiny(ctx, http.MethodPost, path, host, rawBody)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	return fmt.Sprintf("HTTP %d\n%s", c, strings.TrimSpace(string(raw)))
}

func (b *Bridge) tgLocalJSON(ctx context.Context, method, path string, payload any) string {
	var body io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:11435"+path, body)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	return strings.TrimSpace(string(raw))
}

func (b *Bridge) tgApplySetting(ctx context.Context, text string) string {
	f := strings.Fields(strings.TrimPrefix(text, "/set "))
	if len(f) < 2 {
		return tgUsage(ctx, "/set <idle_unload_minutes|max_output_tokens|max_context_chars|default_model|web_tools|tiinyos_compat|lan_passthrough|offline_mode|tls_auto> <value>")
	}
	k, v := f[0], f[1]
	envMap := map[string]string{
		"idle_unload_minutes": "TIINY_IDLE_UNLOAD_MINUTES",
		"max_output_tokens":   "TIINY_MAX_OUTPUT_TOKENS",
		"max_context_chars":   "TIINY_MAX_CONTEXT_CHARS",
		"default_model":       "TIINY_DEFAULT_MODEL",
		"web_tools":           "TIINY_WEB_TOOLS",
		"tiinyos_compat":      "TIINYOS_COMPAT",
		"lan_passthrough":     "BRIDGE_LAN_PASSTHROUGH",
		"offline_mode":        "BRIDGE_OFFLINE",
		"tls_auto":            "BRIDGE_TLS_AUTO",
	}
	envKey, ok := envMap[k]
	if !ok {
		return trCtx(ctx, "telegram.unknown_setting", "key", k)
	}
	persisted, err := persistInitEnvVars(map[string]string{envKey: v})
	return trCtx(ctx, "telegram.setting_saved", "key", k, "value", v, "persisted", strconv.FormatBool(persisted), "error", tgErrText(err))
}

func (b *Bridge) tgRestartSelf() error {
	return execCommandRestart()
}

// tgPullHFOllamaAsync outlives the triggering update, so it keeps only the
// sender's language from ctx and sends its progress on a detached context.
func (b *Bridge) tgPullHFOllamaAsync(ctx context.Context, tgClient *http.Client, chatID int64, model string) {
	sendCtx := withLang(context.Background(), langFromContext(ctx))
	if model == "" {
		b.tgSendMessage(sendCtx, tgClient, chatID, tgUsage(sendCtx, "/hf_pull <hf.co/owner/repo>"))
		return
	}
	b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_started", "model", model))
	b.goSafe("telegram-hf-pull", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		body, _ := json.Marshal(map[string]any{"model": model, "stream": true})
		req := httptest.NewRequest(http.MethodPost, "/router/hf/ollama/pull", bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if b.cfg.BridgeToken != "" {
			req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
		}
		pr, pw := io.Pipe()
		rw := &tgPipeResponseWriter{header: make(http.Header), pw: pw}
		b.goSafe("telegram-hf-pull-proxy", func() {
			b.ServeHTTP(rw, req)
			_ = pw.Close()
		}, GoSafeOptions{OnPanic: func(recovered any) {
			_ = pw.CloseWithError(fmt.Errorf("HF pull bridge panic: %v", recovered))
		}})
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 1024), 256*1024)
		lastStatus := ""
		lastUpdate := time.Now()
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev map[string]any
			if json.Unmarshal([]byte(line), &ev) == nil {
				if errMsg, _ := ev["error"].(string); errMsg != "" {
					b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_failed", "model", model, "error", errMsg))
					return
				}
				if st, _ := ev["status"].(string); st != "" && st != lastStatus && time.Since(lastUpdate) >= 8*time.Second {
					lastStatus = st
					lastUpdate = time.Now()
					b.tgSendMessage(sendCtx, tgClient, chatID, fmt.Sprintf("[%s] %s", model, st))
				}
			}
		}
		if rw.status >= 400 {
			b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_failed_http", "model", model, "code", strconv.Itoa(rw.status)))
			return
		}
		b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_finished", "model", model, "status", lastStatus))
	}, GoSafeOptions{OnPanic: func(recovered any) {
		b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_internal_error", "error", fmt.Sprint(recovered)))
	}})
}

type tgPipeResponseWriter struct {
	header http.Header
	pw     *io.PipeWriter
	status int
}

func (w *tgPipeResponseWriter) Header() http.Header { return w.header }
func (w *tgPipeResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}
func (w *tgPipeResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.pw.Write(p)
}
func (w *tgPipeResponseWriter) Flush() {}

func redactTelegramSecrets(raw string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return raw
	}
	delete(m, "token")
	delete(m, "api_key")
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return raw
	}
	return string(out)
}

func redactWireGuardPeerSecrets(raw string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return raw
	}
	delete(m, "qr_svg")
	if cfg, ok := m["config"].(string); ok {
		lines := strings.Split(cfg, "\n")
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "PrivateKey") {
				lines[i] = "PrivateKey = <REDACTED_USE_WEBUI_OR_CLI>"
			}
		}
		m["config"] = strings.Join(lines, "\n")
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return raw
	}
	return string(out)
}
