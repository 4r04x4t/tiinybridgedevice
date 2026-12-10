package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    *tgUser    `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgInlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type tgConvMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type tgChatState struct {
	Model        string
	SystemPrompt string
	History      []tgConvMessage
	LastPrompt   string
	UpdatedAt    time.Time
}

type pendingConfirm struct {
	ChatID    int64
	Command   string
	ExpiresAt time.Time
}

var (
	tgConvMu    sync.Mutex
	tgConvStore = map[int64]*tgChatState{}

	tgConfirmMu    sync.Mutex
	tgConfirmStore = map[string]pendingConfirm{}
)

func getOrCreateTGChatState(chatID int64) *tgChatState {
	tgConvMu.Lock()
	defer tgConvMu.Unlock()
	if st, ok := tgConvStore[chatID]; ok {
		st.UpdatedAt = time.Now()
		return st
	}
	if len(tgConvStore) >= 20 {
		var oldestID int64
		var oldestTime time.Time
		for id, s := range tgConvStore {
			if oldestTime.IsZero() || s.UpdatedAt.Before(oldestTime) {
				oldestID = id
				oldestTime = s.UpdatedAt
			}
		}
		delete(tgConvStore, oldestID)
	}
	st := &tgChatState{UpdatedAt: time.Now()}
	tgConvStore[chatID] = st
	return st
}

func (b *Bridge) tgSendWithKeyboard(ctx context.Context, tgClient *http.Client, chatID int64, text string, rows [][]tgInlineButton) {
	if b.cfg.TGToken == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": map[string]any{"inline_keyboard": rows},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", b.cfg.TGToken), bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := tgClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) tgAnswerCallbackQuery(ctx context.Context, tgClient *http.Client, id, text string) {
	if b.cfg.TGToken == "" || id == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{"callback_query_id": id, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/answerCallbackQuery", b.cfg.TGToken), bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := tgClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) tgSendMenu(ctx context.Context, tgClient *http.Client, chatID int64) {
	rows := [][]tgInlineButton{
		{{Text: "Status", CallbackData: "menu:status"}, {Text: "Models", CallbackData: "menu:models"}, {Text: "Running", CallbackData: "menu:running"}},
		{{Text: "Logs", CallbackData: "menu:logs"}, {Text: "Benchmark", CallbackData: "menu:bench"}, {Text: "Donate", CallbackData: "menu:donate"}},
	}
	b.tgSendWithKeyboard(ctx, tgClient, chatID, "Tiiny Bridge Menu — choose an action or send any message to chat:", rows)
}

func (b *Bridge) tgRequestConfirm(ctx context.Context, tgClient *http.Client, chatID int64, cmd string) {
	tok := randID("cfm")
	if len(tok) > 16 {
		tok = tok[:16]
	}
	tgConfirmMu.Lock()
	if len(tgConfirmStore) > 32 {
		tgConfirmStore = map[string]pendingConfirm{}
	}
	tgConfirmStore[tok] = pendingConfirm{ChatID: chatID, Command: cmd, ExpiresAt: time.Now().Add(2 * time.Minute)}
	tgConfirmMu.Unlock()
	rows := [][]tgInlineButton{{
		{Text: "Confirm: " + cmd, CallbackData: "cfm:" + tok},
		{Text: "Cancel", CallbackData: "cxl:" + tok},
	}}
	label := "Confirm action: "
	b.tgSendWithKeyboard(ctx, tgClient, chatID, label+cmd, rows)
}

func (b *Bridge) handleTGCallbackQuery(ctx context.Context, tgClient *http.Client, cq *tgCallbackQuery) {
	if cq == nil || cq.Message == nil {
		return
	}
	chatID := cq.Message.Chat.ID
	data := strings.TrimSpace(cq.Data)
	b.tgAnswerCallbackQuery(ctx, tgClient, cq.ID, "OK")
	if strings.HasPrefix(data, "proc:") {
		b.handleTGForwardCallback(ctx, tgClient, chatID, data)
		return
	}

	switch {
	case data == "menu:status":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchStatus(ctx))
	case data == "menu:models":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgFetchModels(ctx))
	case data == "menu:running":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgTiinyGet(ctx, "/api/v1/models/running", ""))
	case data == "menu:logs":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?format=text&limit=25", nil))
	case data == "menu:bench":
		b.tgSendMessage(ctx, tgClient, chatID, "Send `/benchmark smoke <model1,model2>` to run sequential benchmark.")
	case data == "menu:donate":
		reply, _ := b.handleTGAdminCommand(ctx, "/donate")
		b.tgSendMessage(ctx, tgClient, chatID, reply)
	case strings.HasPrefix(data, "cxl:"):
		tok := strings.TrimPrefix(data, "cxl:")
		tgConfirmMu.Lock()
		delete(tgConfirmStore, tok)
		tgConfirmMu.Unlock()
		b.tgSendMessage(ctx, tgClient, chatID, "Canceled.")
	case strings.HasPrefix(data, "cfm:"):
		tok := strings.TrimPrefix(data, "cfm:")
		tgConfirmMu.Lock()
		pend, ok := tgConfirmStore[tok]
		if ok {
			delete(tgConfirmStore, tok)
		}
		tgConfirmMu.Unlock()
		if !ok || pend.ChatID != chatID || time.Now().After(pend.ExpiresAt) {
			b.tgSendMessage(ctx, tgClient, chatID, "Confirmation expired or invalid.")
			return
		}
		b.tgExecuteConfirmed(ctx, tgClient, chatID, pend.Command)
	}
}

func (b *Bridge) tgExecuteConfirmed(ctx context.Context, tgClient *http.Client, chatID int64, cmd string) {
	if strings.HasPrefix(cmd, "/route ") {
		fields := strings.Fields(cmd)
		if len(fields) < 3 || len(fields) > 4 {
			b.tgSendMessage(ctx, tgClient, chatID, "Invalid route confirmation.")
			return
		}
		client := fields[1]
		mode := fields[2]
		duration := ""
		if len(fields) == 4 {
			duration = fields[3]
		}
		route, err := b.routes.Set(client, mode, duration)
		if err != nil {
			b.tgSendMessage(ctx, tgClient, chatID, err.Error())
			return
		}
		b.tgSendMessage(ctx, tgClient, chatID, "Route set to "+route.Mode)
		return
	}
	switch cmd {
	case "/unload_all":
		base := b.activeDeviceURL()
		if base == nil {
			b.tgSendMessage(ctx, tgClient, chatID, "No Tiiny device configured.")
			return
		}
		c, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("unload_all -> http=%d err=%v %s", c, err, strings.TrimSpace(string(raw))))
	case "/tiiny_reboot":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/reboot/", "", map[string]any{}))
	case "/tiiny_shutdown":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/shutdown/", "", map[string]any{}))
	case "/power off":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/ac_power/", "", map[string]bool{"ac_power": false, "enabled": false}))
	case "/router_wifi off":
		b.tgSendMessage(ctx, tgClient, chatID, b.tgLocalJSON(ctx, http.MethodPost, "/router/wifi", map[string]bool{"enabled": false}))
	case "/restart":
		b.tgSendMessage(ctx, tgClient, chatID, "Restarting tiiny-bridge...")
		b.goSafe("telegram-confirmed-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = b.tgRestartSelf()
		})
	}
}

func (b *Bridge) tgChatWithMemory(ctx context.Context, chatID int64, prompt string) string {
	st := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	model := st.Model
	sys := st.SystemPrompt
	hist := append([]tgConvMessage(nil), st.History...)
	tgConvMu.Unlock()

	if model == "" {
		model = b.tgPickModel(ctx)
	}
	if model == "" {
		return "No active model found on Tiiny (use /models or /model <id>)."
	}

	var msgs []tgConvMessage
	if sys != "" {
		msgs = append(msgs, tgConvMessage{Role: "system", Content: sys})
	}
	msgs = append(msgs, hist...)
	msgs = append(msgs, tgConvMessage{Role: "user", Content: prompt})

	reqBody, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": msgs,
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
	if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Choices) == 0 {
		return strings.TrimSpace(rec.Body.String())
	}
	ans := strings.TrimSpace(resp.Choices[0].Message.Content)

	tgConvMu.Lock()
	st.LastPrompt = prompt
	st.History = append(st.History, tgConvMessage{Role: "user", Content: prompt}, tgConvMessage{Role: "assistant", Content: ans})
	if len(st.History) > 10 {
		st.History = st.History[len(st.History)-10:]
	}
	totalBytes := 0
	for _, m := range st.History {
		totalBytes += len(m.Content)
	}
	for totalBytes > 8192 && len(st.History) > 2 {
		totalBytes -= len(st.History[0].Content) + len(st.History[1].Content)
		st.History = st.History[2:]
	}
	tgConvMu.Unlock()
	return ans
}

func (b *Bridge) handleTGExtendedCommand(ctx context.Context, tgClient *http.Client, chatID int64, text string) (string, bool) {
	kind, argument, ok := parseTGExtendedCommand(text)
	if !ok {
		return "", false
	}
	switch kind {
	case tgExtendedNew, tgExtendedSystem, tgExtendedModel, tgExtendedRegenerate, tgExtendedWhoAmI:
		return b.handleTGConversationCommand(ctx, chatID, kind, argument), true
	case tgExtendedAgent:
		return b.handleTGAgentCommand(ctx, argument), true
	case tgExtendedErrors, tgExtendedLogs, tgExtendedReport, tgExtendedBenchmark,
		tgExtendedTestModel, tgExtendedResearch, tgExtendedPresetList:
		return b.handleTGLocalCommand(ctx, kind, argument), true
	case tgExtendedPresetUse:
		return handleTGPresetUseCommand(chatID, argument), true
	}
	return "", false
}

type tgExtendedCommandKind uint8

const (
	tgExtendedNew tgExtendedCommandKind = iota
	tgExtendedSystem
	tgExtendedModel
	tgExtendedAgent
	tgExtendedRegenerate
	tgExtendedWhoAmI
	tgExtendedErrors
	tgExtendedLogs
	tgExtendedReport
	tgExtendedBenchmark
	tgExtendedTestModel
	tgExtendedResearch
	tgExtendedPresetList
	tgExtendedPresetUse
)

var tgExtendedCommandMatchers = []struct {
	exact  string
	prefix string
	kind   tgExtendedCommandKind
}{
	{exact: "/new", kind: tgExtendedNew},
	{prefix: "/system ", kind: tgExtendedSystem},
	{prefix: "/model ", kind: tgExtendedModel},
	{prefix: "/agent ", kind: tgExtendedAgent},
	{exact: "/regenerate", kind: tgExtendedRegenerate},
	{exact: "/whoami", kind: tgExtendedWhoAmI},
	{exact: "/errors", kind: tgExtendedErrors},
	{prefix: "/logs ", kind: tgExtendedLogs},
	{exact: "/report", kind: tgExtendedReport},
	{prefix: "/benchmark ", kind: tgExtendedBenchmark},
	{prefix: "/testmodel ", kind: tgExtendedTestModel},
	{prefix: "/research ", kind: tgExtendedResearch},
	{exact: "/preset list", kind: tgExtendedPresetList},
	{exact: "/presets", kind: tgExtendedPresetList},
	{prefix: "/preset use ", kind: tgExtendedPresetUse},
}

func parseTGExtendedCommand(text string) (tgExtendedCommandKind, string, bool) {
	for _, matcher := range tgExtendedCommandMatchers {
		if matcher.exact != "" && text == matcher.exact {
			return matcher.kind, "", true
		}
		if matcher.prefix != "" && strings.HasPrefix(text, matcher.prefix) {
			return matcher.kind, strings.TrimSpace(strings.TrimPrefix(text, matcher.prefix)), true
		}
	}
	return 0, "", false
}

func (b *Bridge) handleTGConversationCommand(ctx context.Context, chatID int64, kind tgExtendedCommandKind, argument string) string {
	if kind == tgExtendedWhoAmI {
		return fmt.Sprintf("chat_id=%d", chatID)
	}
	state := getOrCreateTGChatState(chatID)
	switch kind {
	case tgExtendedNew:
		tgConvMu.Lock()
		state.History = nil
		state.LastPrompt = ""
		tgConvMu.Unlock()
		return "Conversation history cleared."
	case tgExtendedSystem:
		tgConvMu.Lock()
		state.SystemPrompt = argument
		tgConvMu.Unlock()
		return "System prompt updated for this chat."
	case tgExtendedModel:
		tgConvMu.Lock()
		state.Model = argument
		tgConvMu.Unlock()
		return "Chat model set to: " + argument
	case tgExtendedRegenerate:
		tgConvMu.Lock()
		last := state.LastPrompt
		if len(state.History) >= 2 {
			state.History = state.History[:len(state.History)-2]
		}
		tgConvMu.Unlock()
		if last == "" {
			return "Nothing to regenerate yet."
		}
		return b.tgChatWithMemory(ctx, chatID, last)
	}
	return ""
}

func (b *Bridge) handleTGAgentCommand(ctx context.Context, argument string) string {
	parts := strings.SplitN(argument, " ", 2)
	if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
		return "Usage: /agent <name> <task>"
	}
	// The bot only answers whitelisted users, who already hold admin commands.
	trace, _ := b.runAgentLoop(withAgentAdmin(ctx), parts[0], parts[1], "", "", nil)
	return fmt.Sprintf("[agent:%s | %s | %d tok]\n%s", trace.Agent, trace.Status, trace.TotalTokens, trace.Result)
}

func (b *Bridge) handleTGLocalCommand(ctx context.Context, kind tgExtendedCommandKind, argument string) string {
	switch kind {
	case tgExtendedErrors:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?level=error&format=text&limit=25", nil)
	case tgExtendedLogs:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?format=text&limit=30&filter="+argument, nil)
	case tgExtendedReport:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs/report", nil)
	case tgExtendedBenchmark:
		parts := strings.Fields(argument)
		if len(parts) < 2 {
			return "Usage: /benchmark <smoke|multilingual|coding|reasoning> <model1,model2>"
		}
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/modeltest", map[string]any{
			"suite": parts[0], "models": strings.Split(parts[1], ","),
		})
	case tgExtendedTestModel:
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/modeltest", map[string]any{
			"suite": "smoke", "models": []string{argument},
		})
	case tgExtendedResearch:
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/research", map[string]any{"query": argument})
	case tgExtendedPresetList:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/presets", nil)
	}
	return ""
}

func handleTGPresetUseCommand(chatID int64, name string) string {
	presetsMu.Lock()
	preset, ok := presetStore[name]
	presetsMu.Unlock()
	if !ok {
		return "Unknown preset: " + name
	}
	state := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	if preset.Model != "" {
		state.Model = preset.Model
	}
	if preset.SystemPrompt != "" {
		state.SystemPrompt = preset.SystemPrompt
	}
	tgConvMu.Unlock()
	return "Applied preset: " + name
}

func (b *Bridge) handleTGRouteCommand(ctx context.Context, tgClient *http.Client, chatID int64, text string) {
	if !parseAllowedUsers(b.cfg.TGAllowedUsers)[chatID] {
		b.tgSendMessage(ctx, tgClient, chatID, "Permission denied: /route is admin-only.")
		return
	}
	fields := strings.Fields(text)
	if len(fields) == 1 {
		route := b.routes.Get("telegram")
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("Route: %s", route.Mode))
		return
	}
	if len(fields) == 2 {
		route := b.routes.Get(fields[1])
		b.tgSendMessage(ctx, tgClient, chatID, fmt.Sprintf("Route for %s: %s", route.Client, route.Mode))
		return
	}
	if len(fields) > 4 {
		b.tgSendMessage(ctx, tgClient, chatID, "Usage: /route <client> <local|cloud|auto> [duration]")
		return
	}
	client, err := normalizeRouteClient(fields[1])
	mode := ""
	if err == nil {
		mode, err = normalizeRouteMode(fields[2])
	}
	duration := ""
	if len(fields) == 4 {
		duration = fields[3]
	}
	if err == nil {
		_, err = parseRouteExpiry(duration)
	}
	if err != nil {
		b.tgSendMessage(ctx, tgClient, chatID, err.Error())
		return
	}
	_ = client
	_ = mode
	b.tgRequestConfirm(ctx, tgClient, chatID, strings.Join(fields, " "))
}

func (b *Bridge) handleRouterTelegramCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "text is required"})
		return
	}
	text := strings.TrimSpace(body.Text)
	if reply, handled := b.handleTGExtendedCommand(r.Context(), b.httpClient, body.ChatID, text); handled {
		writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
		return
	}
	if reply, handled := b.handleTGAdminCommand(r.Context(), text); handled {
		writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": b.tgChatWithMemory(r.Context(), body.ChatID, text)})
}

func (b *Bridge) tgDeleteMessage(ctx context.Context, tgClient *http.Client, chatID, messageID int64) {
	if b.cfg.TGToken == "" || messageID == 0 {
		return
	}
	payload, _ := json.Marshal(map[string]any{"chat_id": chatID, "message_id": messageID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/deleteMessage", b.cfg.TGToken), bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := tgClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) tgHandleWifiConnect(ctx context.Context, tgClient *http.Client, chatID, messageID int64, arg string) {
	// Immediately delete the user's message so the Wi-Fi password is not retained in Telegram history (WF2).
	b.tgDeleteMessage(ctx, tgClient, chatID, messageID)
	parts := strings.SplitN(arg, "|", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
		b.tgSendMessage(ctx, tgClient, chatID, "Usage: /wifi_connect <ssid>|<password> (note: message is deleted automatically; prefer WebUI for passwords)")
		return
	}
	ssid := strings.TrimSpace(parts[0])
	res := b.tgTiinyPost(ctx, "/api/v1/sys/wifi/wifi_connect", "wifi.api.tiiny", map[string]string{"wifi_name": ssid, "password": parts[1]})
	b.sendTelegramText(ctx, tgClient, chatID, fmt.Sprintf("Wi-Fi connect requested for SSID %q (password message deleted): %s", ssid, res))
}

func (b *Bridge) tgSendTyping(ctx context.Context, tgClient *http.Client, chatID int64) {
	if b.cfg.TGToken == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{"chat_id": chatID, "action": "typing"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/sendChatAction", b.cfg.TGToken), bytes.NewReader(payload))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, err := tgClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
}

func (b *Bridge) tgEditMessage(ctx context.Context, tgClient *http.Client, chatID, messageID int64, text string) {
	if b.cfg.TGToken == "" || messageID == 0 {
		return
	}
	payload, _ := json.Marshal(map[string]any{"chat_id": chatID, "message_id": messageID, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/editMessageText", b.cfg.TGToken), bytes.NewReader(payload))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, err := tgClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
}

func (b *Bridge) tgSetMyCommands(ctx context.Context, tgClient *http.Client) {
	if b.cfg.TGToken == "" {
		return
	}
	cmds := []map[string]string{
		{"command": "menu", "description": "Interactive quick menu"},
		{"command": "status", "description": "Device & bridge status"},
		{"command": "models", "description": "List installed models"},
		{"command": "ask", "description": "Ask active model"},
		{"command": "research", "description": "Run local deep research"},
		{"command": "benchmark", "description": "Sequential model benchmark"},
		{"command": "logs", "description": "Show recent bridge logs"},
		{"command": "donate", "description": "Project repo & support"},
	}
	payload, _ := json.Marshal(map[string]any{"commands": cmds})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://api.telegram.org/bot%s/setMyCommands", b.cfg.TGToken), bytes.NewReader(payload))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, err := tgClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
}

func (b *Bridge) sendTelegramText(ctx context.Context, tgClient *http.Client, chatID int64, text string) {
	b.tgSendMessage(ctx, tgClient, chatID, text)
}
