package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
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

	// The handler outlives this request, so it gets a detached context; the
	// sender whitelist and the handler cap are the same as in polling mode.
	b.tgDispatchUpdate(context.Background(), newTelegramHTTPClient(), u)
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

	tgClient := newTelegramHTTPClient()
	b.tgSetMyCommands(ctx, tgClient)
	var offset int64
	var monitor tgPollMonitor

	for ctx.Err() == nil {
		updates, err := b.tgGetUpdates(ctx, tgClient, offset)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			if !tgWait(ctx, monitor.failed(err)) {
				break
			}
			continue
		}
		monitor.succeeded()
		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			b.tgDispatchUpdate(ctx, tgClient, u)
		}
	}
	log.Println("[telegram] bot stopped.")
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

// sendBridgeAlert tells the admins about a bridge incident (component health,
// auth lockouts, cloud budget). Alerts carry admin information, so they go
// only to the private chats of the users tgIsAdminUser accepts, never to every
// allowed user.
func (b *Bridge) sendBridgeAlert(name, message string) {
	if b.bridgeAlertSink != nil {
		b.bridgeAlertSink(name, message)
		return
	}
	if b.cfg.TGToken == "" {
		return
	}
	recipients := b.tgAdminChats()
	if len(recipients) == 0 {
		return
	}
	b.goSafe("bridge-alert-"+name, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, chatID := range recipients {
			b.tgSendMessage(ctx, b.httpClient, chatID, message)
		}
	})
}

// tgHandleAttachment handles a message that is not a text message of its own:
// a forwarded item, a photo, a voice message or an audio file.
func (b *Bridge) tgHandleAttachment(ctx context.Context, tgClient *http.Client, msg *tgMessage) bool {
	chatID := msg.Chat.ID
	switch {
	case isForwardedTGMessage(msg):
		b.handleTGForwardedMessage(ctx, tgClient, msg)
	case len(msg.Photo) > 0:
		b.tgHandlePhoto(ctx, tgClient, chatID, tgPickPhoto(msg.Photo, tgMaxPhotoBytes), msg.Caption)
	case msg.Voice != nil:
		b.tgHandleAudio(ctx, tgClient, chatID, msg.Voice.FileID, "voice.ogg")
	case msg.Audio != nil:
		b.tgHandleAudio(ctx, tgClient, chatID, msg.Audio.FileID, "audio.mp3")
	default:
		return false
	}
	return true
}

func (b *Bridge) handleTGMessage(ctx context.Context, tgClient *http.Client, msg *tgMessage) {
	chatID := msg.Chat.ID
	ctx = b.tgUpdateContext(ctx, msg.From, chatID)
	// The command word is normalised once ("/Menu@my_bot" is "/menu"), so the
	// permission check and every handler below see the same command.
	text := tgNormalizeCommand(msg.Text)
	b.auditTGCommand(ctx, chatID, text)
	if tgIsAdminCommand(text) && !b.tgAdminAllowed(ctx, chatID) {
		b.tgRefuseAdminCommand(ctx, tgClient, msg)
		return
	}
	if b.tgHandleAttachment(ctx, tgClient, msg) {
		return
	}
	if usage, bare := tgCommandUsage[text]; bare {
		b.tgSendMessage(ctx, tgClient, chatID, tgUsage(ctx, usage))
		return
	}
	switch {
	case text == "/start":
		b.tgSendMenu(ctx, tgClient, chatID, trCtx(ctx, "telegram.start_greeting"))

	case text == "/menu":
		b.tgSendMenu(ctx, tgClient, chatID, "")

	// These wait for no device, so their send stays under the handler deadline.
	case text == "/help" || text == "/usage" || tgIsUsageWeek(text):
		reply, _ := b.tgTextCommand(ctx, text)
		b.tgSendMessage(ctx, tgClient, chatID, reply)

	case strings.HasPrefix(text, "/wifi_connect "):
		b.tgHandleWifiConnect(ctx, tgClient, chatID, msg.MessageID, strings.TrimSpace(strings.TrimPrefix(text, "/wifi_connect ")))

	case strings.HasPrefix(text, "/login ") || strings.HasPrefix(text, "/dyndns "):
		b.tgHandleSecretCommand(ctx, tgClient, chatID, msg.MessageID, text)

	case text == "/route" || strings.HasPrefix(text, "/route "):
		b.handleTGRouteCommand(ctx, tgClient, chatID, text)

	case tgNeedsConfirmation(text):
		canonical, _ := tgConfirmationFor(text)
		b.tgRequestConfirm(ctx, tgClient, chatID, canonical)

	case strings.HasPrefix(text, "/img "):
		p := strings.TrimSpace(strings.TrimPrefix(text, "/img "))
		b.tgGenerateImage(ctx, tgClient, chatID, p)

	case strings.HasPrefix(text, "/tts "):
		t := strings.TrimSpace(strings.TrimPrefix(text, "/tts "))
		b.tgGenerateTTS(ctx, tgClient, chatID, t)

	case strings.HasPrefix(text, "/hf_pull "):
		m := strings.TrimSpace(strings.TrimPrefix(text, "/hf_pull "))
		b.tgPullHFOllamaAsync(ctx, tgClient, chatID, m)

	case strings.HasPrefix(text, "/hf_import "):
		if _, ok := tgHFImportPayload(text); !ok {
			b.tgSendMessage(ctx, tgClient, chatID, tgUsageFor(ctx, "/hf_import"))
			return
		}
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.hf_import_started"))
		b.tgReply(ctx, tgClient, chatID, b.tgNativeHFImport(ctx, text))

	default:
		if strings.HasPrefix(text, "/") {
			if reply, handled := b.tgCommandReply(ctx, tgClient, chatID, text); handled {
				b.tgReply(ctx, tgClient, chatID, reply)
				return
			}
			b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.unknown_command"))
			return
		}
		b.tgReply(ctx, tgClient, chatID, b.tgChatWithMemory(ctx, chatID, text))
	}
}

// tgReplyTooLargeError reports a device reply over the limit of the call
// that read it.
type tgReplyTooLargeError struct {
	limit int64
}

func (e *tgReplyTooLargeError) Error() string {
	return "device reply is larger than " + tgByteSize(e.limit)
}

// tgReadBounded reads a reply of at most limit bytes into memory. A longer
// reply is an error and nothing of it is returned: cut silently, it would be
// a broken JSON document that the caller reports as an empty answer.
func tgReadBounded(reply io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reply, limit+1))
	if err == nil && int64(len(raw)) > limit {
		return nil, &tgReplyTooLargeError{limit: limit}
	}
	return raw, err
}

// tgCallTiiny calls the device and returns the status and the reply. A reply
// over tgMaxDeviceReplyBytes is an error.
func (b *Bridge) tgCallTiiny(ctx context.Context, method, path, hostHeader string, body []byte) (int, []byte, error) {
	return b.tgCallTiinyQuery(ctx, method, path, "", hostHeader, body)
}

// tgCallTiinyQuery is tgCallTiiny with a query string. The query must be
// passed here and not appended to path, where "?" would be percent-encoded.
func (b *Bridge) tgCallTiinyQuery(ctx context.Context, method, path, rawQuery, hostHeader string, body []byte) (int, []byte, error) {
	return b.tgCallTiinyLimit(ctx, method, path, rawQuery, hostHeader, body, tgMaxDeviceReplyBytes)
}

// tgCallTiinyLimit is tgCallTiinyQuery for a caller with a reply limit of its
// own, such as the MCP chat tools, whose answers are longer than the short
// replies the bot reads.
func (b *Bridge) tgCallTiinyLimit(ctx context.Context, method, path, rawQuery, hostHeader string, body []byte, limit int64) (int, []byte, error) {
	resp, err := b.tgDeviceResponse(ctx, method, path, rawQuery, hostHeader, body)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := tgReadBounded(resp.Body, limit)
	return resp.StatusCode, raw, err
}

// tgDeviceReplySize posts a small request to the device and measures the
// reply without keeping it, for callers that only report how much was
// generated (an image, speech). It returns the status, the size and the start
// of the reply for error messages. A reply over limit is an error.
func (b *Bridge) tgDeviceReplySize(ctx context.Context, path, hostHeader string, body []byte, limit int64) (int, int64, string, error) {
	resp, err := b.tgDeviceResponse(ctx, http.MethodPost, path, "", hostHeader, body)
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()
	head := &tgHeadBuffer{max: tgMaxErrorDetailBytes}
	size, err := io.Copy(head, &tgCappedReader{src: resp.Body, limit: limit})
	return resp.StatusCode, size, strings.TrimSpace(string(head.kept)), err
}

// tgDeviceResponse sends a small request to the device and returns the open
// reply, so a large one can be streamed. The caller closes the body.
func (b *Bridge) tgDeviceResponse(ctx context.Context, method, path, rawQuery, hostHeader string, body []byte) (*http.Response, error) {
	base := b.tgOpenAIBase()
	targetURL := joinUpstreamURL(base, path, rawQuery)
	return b.tgDeviceResponseURL(ctx, method, targetURL, hostHeader, body)
}

func (b *Bridge) tgDeviceResponseURL(ctx context.Context, method, targetURL, hostHeader string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	if hostHeader != "" {
		req.Host = hostHeader
	} else {
		req.Host = req.URL.Host
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return b.httpClient.Do(req)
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
	ids, failure := b.tgInstalledModelIDs(ctx)
	if failure != "" {
		return failure
	}
	if len(ids) == 0 {
		return trCtx(ctx, "telegram.no_models")
	}
	for i := range ids {
		ids[i] = "- " + ids[i]
	}
	return trCtx(ctx, "telegram.models_title") + "\n" + strings.Join(ids, "\n")
}

func (b *Bridge) tgInstalledModelIDs(ctx context.Context) ([]string, string) {
	base := b.activeDeviceURL()
	if base == nil {
		return b.tgModelIDs(ctx)
	}
	code, raw, err := b.tgCallTiinyLimit(ctx, http.MethodGet, "/api/v1/models", "", base.Host, nil, 512*1024)
	if err != nil {
		return nil, trCtx(ctx, "telegram.models_error", "error", err.Error())
	}
	if code >= http.StatusBadRequest {
		return nil, fmt.Sprintf("HTTP %d: %s", code, string(raw))
	}
	ids, ok := decodeTelegramModelIDs(raw)
	if !ok {
		return nil, trCtx(ctx, "telegram.models_error", "error", "invalid model list")
	}
	return ids, ""
}

func decodeTelegramModelIDs(raw []byte) ([]string, bool) {
	type model struct {
		ID       string `json:"id"`
		Model    string `json:"model"`
		ModelID  string `json:"model_id"`
		FullName string `json:"fullname"`
		Name     string `json:"name"`
	}
	var wrapped struct {
		Data *[]model `json:"data"`
	}
	var entries []model
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Data != nil {
		entries = *wrapped.Data
	} else if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil, false
	}
	var ids []string
	for _, entry := range entries {
		for _, id := range []string{entry.ID, entry.Model, entry.ModelID, entry.FullName, entry.Name} {
			if strings.TrimSpace(id) != "" {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids, true
}

func (b *Bridge) tgModelIDs(ctx context.Context) ([]string, string) {
	code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
	if err != nil {
		return nil, trCtx(ctx, "telegram.models_error", "error", err.Error())
	}
	if code >= 400 {
		return nil, fmt.Sprintf("HTTP %d: %s", code, string(raw))
	}
	norm, err := normalizeModelsBytes(raw)
	if err != nil {
		return nil, string(raw)
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(norm, &parsed); err != nil {
		return nil, trCtx(ctx, "telegram.no_models")
	}
	var ids []string
	for _, m := range parsed.Data {
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		req := newInternalRequest(http.MethodGet, "/api/v1/models", nil).WithContext(ctx)
		for _, model := range b.installedChatModels(req) {
			if id, ok := model["id"].(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids, ""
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

// tgLoadModel starts a model and reports what really happened: "ready" only
// when the device lists the model as running afterwards. An unknown model, a
// refused name or a failed start is reported as a failure.
func (b *Bridge) tgLoadModel(ctx context.Context, modelID string) string {
	base := b.activeDeviceURL()
	if base == nil {
		return trCtx(ctx, "telegram.control_needs_device")
	}
	if modelID == "" {
		return trCtx(ctx, "telegram.model_id_required")
	}
	b.ensureModelRunning(ctx, modelID)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/api/v1/models/running", base.Host, nil)
	if err == nil && code < http.StatusBadRequest && isModelRunning(raw, modelID) {
		return trCtx(ctx, "telegram.model_ready", "model", modelID)
	}
	return trCtx(ctx, "telegram.model_load_failed", "model", modelID)
}

func (b *Bridge) tgPickModel(ctx context.Context) string {
	if b.cfg.TGModel != "" {
		return b.cfg.TGModel
	}
	ids, _ := b.tgModelIDs(ctx)
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// tgNoModelText names a closed data disk when that is why no model is found.
func (b *Bridge) tgNoModelText(ctx context.Context, text string) string {
	if b.closedDiskDetail(http.StatusBadGateway) != "" {
		return trCtx(ctx, "telegram.data_locked")
	}
	return text
}

func (b *Bridge) tgChat(ctx context.Context, prompt string) string {
	model := b.tgPickModel(ctx)
	if model == "" {
		return b.tgNoModelText(ctx, trCtx(ctx, "telegram.no_active_model"))
	}
	rec := b.tgChatCompletion(ctx, map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	})
	if rec.Code >= 400 {
		return tgChatErrorText(ctx, model, rec)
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

// tgWebSearchBlocked says why /web may not search the web, or returns "": the
// query must not leave an --offline bridge, nor a command API request that
// itself sent X-EGRESS: local.
func (b *Bridge) tgWebSearchBlocked(ctx context.Context) string {
	if b.cfg.OfflineMode {
		return toolReasonOffline
	}
	if explicitLocal, _ := ctx.Value(tgCallerEgressKey{}).(bool); explicitLocal {
		return researchReasonLocalHeader
	}
	return ""
}

func (b *Bridge) tgWebChat(ctx context.Context, query string) string {
	if reason := b.tgWebSearchBlocked(ctx); reason != "" {
		return trCtx(ctx, "telegram.web_search_error", "error", reason)
	}
	results, err := webSearchDDG(ctx, query)
	if err != nil {
		return trCtx(ctx, "telegram.web_search_error", "error", err.Error())
	}
	prompt := trCtx(ctx, "telegram.web_prompt", "query", query, "results", results)
	return b.tgChat(ctx, prompt)
}

func (b *Bridge) tgVaultQuery(ctx context.Context, q string) string {
	if q == "" {
		return tgUsageFor(ctx, "/vault")
	}
	answer, err := b.vaultQueryAnswer(ctx, q)
	if failed, ok := err.(*vaultQueryError); ok {
		return trCtx(ctx, "telegram.vault_error", "code", strconv.Itoa(failed.code), "error", tgErrText(failed.err), "detail", failed.detail)
	}
	return answer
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
			usbOK, devIP, wifiOK, b.auth.Get() != "", busy, b.cfg.IdleUnloadMinutes, b.cfg.OfflineMode, b.dynDNSSettings().domain), true
	case text == "/selftest":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/selftest", nil), true
	case text == "/benchmark_runs":
		return tgBenchmarkRuns(), true
	case strings.HasPrefix(text, "/benchmark_results "):
		return tgBenchmarkResults(ctx, strings.TrimSpace(strings.TrimPrefix(text, "/benchmark_results "))), true
	case strings.HasPrefix(text, "/benchmark_rerun ") || strings.HasPrefix(text, "/benchmark_cancel "):
		return b.tgBenchmarkAction(ctx, text), true
	case text == "/logs":
		lines := globalLogBuf.Snapshot()
		if len(lines) > 15 {
			lines = lines[len(lines)-15:]
		}
		return strings.Join(lines, "\n"), true
	case text == "/disconnects":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?filter=disconnect&format=text&limit=30", nil), true
	case text == "/clear_logs":
		return b.tgLocalJSON(ctx, http.MethodDelete, "/router/logs", nil), true
	case text == "/router":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/info", nil), true
	case text == "/devices":
		devs := b.discoverTiinyDevices(ctx)
		out, _ := json.MarshalIndent(devs, "", "  ")
		return string(out), true
	case strings.HasPrefix(text, "/use_device "):
		return b.tgUseDevice(ctx, strings.TrimSpace(strings.TrimPrefix(text, "/use_device "))), true
	case text == "/npu":
		return b.tgTiinyGet(ctx, "/api/v1/npu/status", ""), true
	case text == "/sysstatus":
		return b.tgTiinyGet(ctx, "/api/v1/sys/status", ""), true
	case text == "/hf_models":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/ollama/models", nil), true
	case strings.HasPrefix(text, "/download "):
		model := strings.TrimSpace(strings.TrimPrefix(text, "/download "))
		if len(model) > 256 || !validHFRepoID(model) {
			return tgUsageFor(ctx, "/download"), true
		}
		return b.tgControlModel(ctx, model, "download"), true
	case strings.HasPrefix(text, "/model_delete "):
		return b.tgDeleteNativeModel(ctx, strings.TrimSpace(strings.TrimPrefix(text, "/model_delete "))), true
	case text == "/hf_ps":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/ollama/ps", nil), true
	case text == "/hf_mem":
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/memory", nil), true
	case text == "/hf_jobs":
		return tgFormatHFStatus(ctx, b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/import/jobs", nil)), true
	case text == "/hf_toolkits":
		return tgFormatHFStatus(ctx, b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/import/toolkits", nil)), true
	case strings.HasPrefix(text, "/hf_files "):
		return b.tgHFFiles(ctx, strings.TrimSpace(strings.TrimPrefix(text, "/hf_files "))), true
	case strings.HasPrefix(text, "/hf_import ") || strings.HasPrefix(text, "/hf_inspect "):
		return b.tgNativeHFImport(ctx, text), true
	case strings.HasPrefix(text, "/hf_load "):
		return b.tgLoadHFModel(ctx, strings.Fields(strings.TrimPrefix(text, "/hf_load "))), true
	case strings.HasPrefix(text, "/hf_unload "):
		model := strings.TrimSpace(strings.TrimPrefix(text, "/hf_unload "))
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"model": model}), true
	case text == "/hf_unload_all":
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"all": true}), true
	case strings.HasPrefix(text, "/hf_del "):
		m := strings.TrimSpace(strings.TrimPrefix(text, "/hf_del "))
		return b.tgLocalJSON(ctx, http.MethodDelete, "/router/hf/ollama/delete", map[string]string{"model": m}), true
	case strings.HasPrefix(text, "/hf_ask "):
		parts := strings.Fields(strings.TrimSpace(strings.TrimPrefix(text, "/hf_ask ")))
		if len(parts) < 2 {
			return tgUsageFor(ctx, "/hf_ask"), true
		}
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/hf/ollama/chat", map[string]any{
			"model": parts[0], "messages": []map[string]string{{"role": "user", "content": strings.Join(parts[1:], " ")}}, "stream": false,
		}), true
	case strings.HasPrefix(text, "/client_config "):
		parts := strings.Fields(strings.TrimSpace(strings.TrimPrefix(text, "/client_config ")))
		if len(parts) < 1 {
			return tgUsageFor(ctx, "/client_config"), true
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
		return b.tgTiinyPost(ctx, "/api/v1/webapp/start", "", map[string]string{"app_container_name": name}), true
	case strings.HasPrefix(text, "/webapp_stop "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/webapp_stop "))
		return b.tgTiinyPost(ctx, "/api/v1/webapp/stop", "", map[string]string{"app_container_name": name}), true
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
		if errors.Is(err, errLoginRefused) {
			raw = nil // the reply may hold device keys
		}
		if err != nil || c >= 400 {
			return trCtx(ctx, "telegram.login_failed", "code", strconv.Itoa(c), "error", tgErrText(err), "detail", strings.TrimSpace(string(raw))), true
		}
		ok, _ := persistInitEnvVars(map[string]string{"TIINY_PASSWORD": pw, "TIINY_API_KEY": b.auth.Get()})
		if ok {
			b.rememberDevicePassword(pw)
		}
		if b.openDataDiskAfterLogin(ctx, raw) == dataLocked {
			return trCtx(ctx, "telegram.login_data_locked"), true
		}
		return fmt.Sprintf("Login OK, token_captured=%v persisted=%v", b.auth.Get() != "", ok), true
	case text == "/vault_files":
		return b.tgTiinyGet(ctx, "/kb/sources/files", "kb.tiiny.local"), true
	case strings.HasPrefix(text, "/vault_delete "):
		return b.tgVaultDelete(ctx, strings.TrimSpace(strings.TrimPrefix(text, "/vault_delete "))), true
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
			return tgUsageFor(ctx, "/wifi_connect"), true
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
		return b.tgWireGuardPeer(ctx, strings.Fields(strings.TrimPrefix(text, "/wg_peer"))), true
	case strings.HasPrefix(text, "/dyndns "):
		f := strings.Fields(strings.TrimPrefix(text, "/dyndns "))
		if len(f) < 3 {
			return tgUsageFor(ctx, "/dyndns"), true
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

func (b *Bridge) tgLoadHFModel(ctx context.Context, args []string) string {
	if len(args) < 1 || len(args) > 2 {
		return tgUsageFor(ctx, "/hf_load")
	}
	payload := map[string]any{"model": args[0]}
	if len(args) == 2 {
		payload["keep_alive"] = args[1]
	}
	return b.tgLocalJSON(ctx, http.MethodPost, "/router/hf/ollama/load", payload)
}

func (b *Bridge) tgRestartSelf() error {
	return execCommandRestart()
}

// tgHFPullLimit ends a pull that takes too long; the bridge runs only one.
const tgHFPullLimit = 30 * time.Minute

// tgPullHFOllamaAsync outlives the triggering update, so it keeps only the
// sender's language from ctx and sends its progress on a detached context.
func (b *Bridge) tgPullHFOllamaAsync(ctx context.Context, tgClient *http.Client, chatID int64, model string) {
	sendCtx := withLang(context.Background(), langFromContext(ctx))
	if model == "" {
		b.tgSendMessage(sendCtx, tgClient, chatID, tgUsageFor(sendCtx, "/hf_pull"))
		return
	}
	b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_started", "model", model))
	b.goSafe("telegram-hf-pull", func() {
		ctx, cancel := context.WithTimeout(context.Background(), tgHFPullLimit)
		defer cancel()
		body, _ := json.Marshal(map[string]any{"model": model, "stream": true})
		req := newInternalRequest(http.MethodPost, "/router/hf/ollama/pull", bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if b.cfg.BridgeToken != "" {
			req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
		}
		pr, pw := io.Pipe()
		// Reading stops at an error line. Closing the pipe ends the proxy then;
		// it would otherwise block on its next write and keep the pull slot.
		defer pr.Close()
		rw := &tgPipeResponseWriter{header: make(http.Header), pw: pw}
		b.goSafe("telegram-hf-pull-proxy", func() {
			b.ServeHTTP(rw, req)
			_ = pw.Close()
		}, GoSafeOptions{OnPanic: func(recovered any) {
			_ = pw.CloseWithError(fmt.Errorf("HF pull bridge panic: %v", recovered))
		}})
		status, err := b.tgFollowHFPull(sendCtx, tgClient, chatID, model, pr)
		end := tgHFPullEnd{status: status, code: rw.status, err: err, expired: ctx.Err() != nil}
		b.tgSendMessage(sendCtx, tgClient, chatID, end.text(sendCtx, model))
	}, GoSafeOptions{OnPanic: func(recovered any) {
		b.tgSendMessage(sendCtx, tgClient, chatID, trCtx(sendCtx, "telegram.hf_pull_internal_error", "error", fmt.Sprint(recovered)))
	}})
}

// tgFollowHFPull reads the progress lines of a pull and sends a new status to
// the chat at most every 8 seconds. It returns the status of the last line,
// and an error for an error line or a failed read.
func (b *Bridge) tgFollowHFPull(ctx context.Context, tgClient *http.Client, chatID int64, model string, progress io.Reader) (string, error) {
	sc := bufio.NewScanner(progress)
	sc.Buffer(make([]byte, 1024), 256*1024)
	last, sent, sentAt := "", "", time.Now()
	for sc.Scan() {
		var line struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if line.Error != "" {
			return last, errors.New(line.Error)
		}
		if line.Status == "" {
			continue
		}
		last = line.Status
		if last != sent && time.Since(sentAt) >= 8*time.Second {
			sent, sentAt = last, time.Now()
			b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("[%s] %s", model, last))
		}
	}
	return last, sc.Err()
}

// tgHFPullEnd is what is known once the progress stream of a pull has ended.
type tgHFPullEnd struct {
	status  string // of the last progress line
	code    int    // HTTP status of the pull route
	err     error  // an error line of Ollama, or a failed read
	expired bool   // tgHFPullLimit has passed
}

// text is the final message for the chat. Only {"status":"success"} as the
// last line proves that the model is complete: the relay ends a stream that
// broke off like one that finished.
func (e tgHFPullEnd) text(ctx context.Context, model string) string {
	reason := ""
	switch {
	case e.err != nil:
		reason = e.err.Error()
	case e.status == "success":
		return trCtx(ctx, "telegram.hf_pull_finished", "model", model, "status", e.status)
	case e.expired:
		reason = trCtx(ctx, "telegram.hf_pull_time_limit", "minutes", strconv.Itoa(int(tgHFPullLimit/time.Minute)))
	case e.code >= http.StatusBadRequest:
		return trCtx(ctx, "telegram.hf_pull_failed_http", "model", model, "code", strconv.Itoa(e.code))
	default:
		reason = trCtx(ctx, "telegram.hf_pull_incomplete")
	}
	return trCtx(ctx, "telegram.hf_pull_failed", "model", model, "error", reason)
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

// tgWireGuardPeerUsage is the /wg_peer syntax. It is not in tgCommandUsage:
// a bare /wg_peer answers with the reason for the key as well.
const tgWireGuardPeerUsage = "/wg_peer [name] <client_pubkey>"

// tgWireGuardPeer adds a WireGuard peer for a device that made its own key
// pair. A chat is kept on Telegram's servers, so the bot never has a private
// key generated and never sends one: without the device's public key it
// explains the safe ways instead of creating a peer.
func (b *Bridge) tgWireGuardPeer(ctx context.Context, args []string) string {
	if len(args) == 0 || !isWireGuardKey(args[len(args)-1]) {
		return trCtx(ctx, "telegram.wg_peer_needs_pubkey") + "\n" + tgUsage(ctx, tgWireGuardPeerUsage)
	}
	payload := map[string]any{
		"action":        "add_peer",
		"peer_name":     strings.Join(args[:len(args)-1], " "),
		"client_pubkey": args[len(args)-1],
		"omit_qr":       true,
	}
	return redactWireGuardPeerSecrets(ctx, b.tgLocalJSON(ctx, http.MethodPost, "/router/vpn", payload))
}

// redactWireGuardPeerSecrets drops the QR code and every PrivateKey line of
// an add_peer reply. It fails closed: a reply it cannot parse, for example
// one cut off at tgMaxLocalReplyBytes, is replaced by a fixed text.
func redactWireGuardPeerSecrets(ctx context.Context, raw string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return trCtx(ctx, "telegram.wg_peer_reply_hidden")
	}
	delete(m, "qr_svg")
	for _, field := range []string{"client_conf", "config"} {
		if conf, ok := m[field].(string); ok {
			m[field] = redactPrivateKeyLines(conf)
		}
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return trCtx(ctx, "telegram.wg_peer_reply_hidden")
	}
	return string(out)
}

func redactPrivateKeyLines(conf string) string {
	lines := strings.Split(conf, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "PrivateKey") {
			lines[i] = "PrivateKey = <YOUR_CLIENT_PRIVATE_KEY>"
		}
	}
	return strings.Join(lines, "\n")
}
