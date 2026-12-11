package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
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
	Model          string
	SystemPrompt   string
	History        []tgConvMessage
	LastPrompt     string
	UpdatedAt      time.Time
	Temperature    float64
	Thinking       bool
	TemperatureSet bool
	ThinkingSet    bool
}

type pendingConfirm struct {
	ChatID int64
	// UserID is the Telegram user who asked for the action; only that user
	// may confirm it (0 = unknown, the chat check alone applies).
	UserID    int64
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
	b.tgCallLogged(ctx, tgClient, "sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": map[string]any{"inline_keyboard": rows},
	})
}

func (b *Bridge) tgAnswerCallbackQuery(ctx context.Context, tgClient *http.Client, id, text string) {
	if id == "" {
		return
	}
	b.tgCallLogged(ctx, tgClient, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text})
}

// tgMenuLayout is the button menu: rows of {label name, callback data}.
var tgMenuLayout = [][][2]string{
	{{"status", "menu:status"}, {"models", "menu:models"}, {"running", "menu:running"}},
	{{"logs", "menu:logs"}, {"benchmark", "menu:bench"}, {"donate", "menu:donate"}},
}

// tgMenuRows builds the menu for one sender. Buttons whose action is
// admin-only (tgAdminCallbacks) are left out unless admin is true, so a user
// never gets a button that only answers "admin only".
func tgMenuRows(ctx context.Context, admin bool) [][]tgInlineButton {
	rows := make([][]tgInlineButton, 0, len(tgMenuLayout))
	for _, layoutRow := range tgMenuLayout {
		var row []tgInlineButton
		for _, button := range layoutRow {
			if admin || !tgAdminCallbacks[button[1]] {
				row = append(row, tgMenuButton(ctx, button[0], button[1]))
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows
}

// tgSendMenu sends the button menu, under intro when there is one (the
// greeting of /start). Admin buttons appear only in an admin's private chat.
func (b *Bridge) tgSendMenu(ctx context.Context, tgClient *http.Client, chatID int64, intro string) {
	title := trCtx(ctx, "telegram.menu.title")
	if intro != "" {
		title = intro + "\n" + title
	}
	b.tgSendWithKeyboard(ctx, tgClient, chatID, title, tgMenuRows(ctx, b.tgAdminAllowed(ctx, chatID)))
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
	tgConfirmStore[tok] = pendingConfirm{ChatID: chatID, UserID: tgSenderID(ctx), Command: cmd, ExpiresAt: time.Now().Add(2 * time.Minute)}
	tgConfirmMu.Unlock()
	rows := [][]tgInlineButton{{
		{Text: trCtx(ctx, "telegram.confirm.button", "command", cmd), CallbackData: "cfm:" + tok},
		{Text: trCtx(ctx, "telegram.confirm.cancel"), CallbackData: "cxl:" + tok},
	}}
	b.tgSendWithKeyboard(ctx, tgClient, chatID, trCtx(ctx, "telegram.confirm.prompt", "command", cmd), rows)
}

func (b *Bridge) handleTGCallbackQuery(ctx context.Context, tgClient *http.Client, cq *tgCallbackQuery) {
	if cq == nil || cq.Message == nil {
		return
	}
	chatID := cq.Message.Chat.ID
	ctx = b.tgUpdateContext(ctx, cq.From, chatID)
	data := strings.TrimSpace(cq.Data)
	b.auditTGButton(ctx, chatID, data)
	if tgAdminCallbacks[data] && !b.tgAdminAllowed(ctx, chatID) {
		b.tgAnswerCallbackQuery(ctx, tgClient, cq.ID, "OK")
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.admin_only"))
		return
	}
	if strings.HasPrefix(data, "proc:") {
		b.handleTGForwardCallback(ctx, tgClient, cq.ID, chatID, data)
		return
	}
	b.tgAnswerCallbackQuery(ctx, tgClient, cq.ID, "OK")

	switch {
	case data == "menu:status":
		b.tgReply(ctx, tgClient, chatID, b.tgFetchStatus(ctx))
	case data == "menu:models":
		b.tgReply(ctx, tgClient, chatID, b.tgFetchModels(ctx))
	case data == "menu:running":
		b.tgReply(ctx, tgClient, chatID, b.tgTiinyGet(ctx, "/api/v1/models/running", ""))
	case data == "menu:logs":
		b.tgReply(ctx, tgClient, chatID, b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?format=text&limit=25", nil))
	case data == "menu:bench":
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.menu.benchmark_hint", "command", "/benchmark smoke <model1,model2>"))
	case data == "menu:donate":
		reply, _ := b.handleTGAdminCommand(ctx, "/donate")
		b.tgReply(ctx, tgClient, chatID, reply)
	case strings.HasPrefix(data, "cxl:"):
		tok := strings.TrimPrefix(data, "cxl:")
		tgConfirmMu.Lock()
		delete(tgConfirmStore, tok)
		tgConfirmMu.Unlock()
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.confirm.canceled"))
	case strings.HasPrefix(data, "cfm:"):
		tok := strings.TrimPrefix(data, "cfm:")
		pend, ok := takeConfirmation(tok, chatID, tgSenderID(ctx))
		if !ok {
			b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.confirm.expired"))
			return
		}
		auditTGConfirmed(ctx, pend.Command)
		b.tgExecuteConfirmed(ctx, tgClient, chatID, pend.Command)
	}
}

func (b *Bridge) tgExecuteConfirmed(ctx context.Context, tgClient *http.Client, chatID int64, cmd string) {
	if strings.HasPrefix(cmd, "/route ") {
		fields := strings.Fields(cmd)
		if len(fields) < 3 || len(fields) > 4 {
			b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.confirm.invalid_route"))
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
			b.tgReply(ctx, tgClient, chatID, err.Error())
			return
		}
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.route_set", "mode", route.Mode))
		return
	}
	switch cmd {
	case "/unload_all":
		base := b.activeDeviceURL()
		if base == nil {
			b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.no_device"))
			return
		}
		c, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
		b.tgReply(ctx, tgClient, chatID, fmt.Sprintf("unload_all -> http=%d err=%v %s", c, err, strings.TrimSpace(string(raw))))
	case "/tiiny_reboot":
		b.tgReply(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/reboot/", "", map[string]any{}))
	case "/tiiny_shutdown":
		b.tgReply(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/shutdown/", "", map[string]any{}))
	case "/power off":
		b.tgReply(ctx, tgClient, chatID, b.tgTiinyPost(ctx, "/api/v1/sys/ac_power/", "", map[string]bool{"ac_power": false, "enabled": false}))
	case "/router_wifi off":
		b.tgReply(ctx, tgClient, chatID, b.tgLocalJSON(ctx, http.MethodPost, "/router/wifi", map[string]any{"enabled": false, "confirm": wifiOffConfirmation}))
	case "/restart":
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.restarting"))
		b.goSafe("telegram-confirmed-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = b.tgRestartSelf()
		})
	default:
		// Confirmed commands without a dedicated case (for example /hf_del)
		// run through the normal admin command table.
		if reply, handled := b.handleTGAdminCommand(ctx, cmd); handled {
			b.tgReply(ctx, tgClient, chatID, reply)
		}
	}
}

func (b *Bridge) tgChatWithMemory(ctx context.Context, chatID int64, prompt string) string {
	return b.tgConversationCompletion(ctx, chatID, prompt, true)
}

func (b *Bridge) tgConversationCompletion(ctx context.Context, chatID int64, prompt string, withHistory bool) string {
	st := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	model := st.Model
	sys := st.SystemPrompt
	var hist []tgConvMessage
	if withHistory {
		hist = append(hist, st.History...)
	}
	temperature, temperatureSet := st.Temperature, st.TemperatureSet
	thinking, thinkingSet := st.Thinking, st.ThinkingSet
	tgConvMu.Unlock()

	if model == "" {
		model = b.tgPickModel(ctx)
	}
	if model == "" {
		return trCtx(ctx, "telegram.no_active_model_chat", "command", "/model <id>")
	}

	var msgs []tgConvMessage
	if sys != "" {
		msgs = append(msgs, tgConvMessage{Role: "system", Content: sys})
	}
	msgs = append(msgs, hist...)
	msgs = append(msgs, tgConvMessage{Role: "user", Content: prompt})

	payload := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   false,
	}
	if temperatureSet {
		payload["temperature"] = temperature
	}
	if thinkingSet {
		payload["enable_thinking"] = thinking
	}
	rec := b.tgChatCompletion(ctx, payload)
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
	if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Choices) == 0 {
		return strings.TrimSpace(rec.Body.String())
	}
	ans := strings.TrimSpace(resp.Choices[0].Message.Content)

	if !withHistory {
		return ans
	}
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
	case tgExtendedNew, tgExtendedSystem, tgExtendedModel, tgExtendedRegenerate, tgExtendedWhoAmI,
		tgExtendedTemperature, tgExtendedThinking:
		return b.handleTGConversationCommand(ctx, chatID, kind, argument), true
	case tgExtendedAgent:
		return b.handleTGAgentCommand(ctx, argument), true
	case tgExtendedErrors, tgExtendedLogs, tgExtendedReport, tgExtendedBenchmark,
		tgExtendedTestModel, tgExtendedResearch, tgExtendedPresetList, tgExtendedHFSearch:
		return b.handleTGLocalCommand(ctx, kind, argument), true
	case tgExtendedPresetUse:
		return handleTGPresetUseCommand(ctx, chatID, argument), true
	case tgExtendedTranslate:
		return b.tgTranslate(ctx, chatID, argument), true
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
	tgExtendedHFSearch
	tgExtendedTemperature
	tgExtendedThinking
	tgExtendedTranslate
)

var tgExtendedCommandMatchers = []struct {
	exact  string
	prefix string
	kind   tgExtendedCommandKind
}{
	{exact: "/new", kind: tgExtendedNew},
	{prefix: "/system ", kind: tgExtendedSystem},
	{prefix: "/model ", kind: tgExtendedModel},
	{prefix: "/temperature ", kind: tgExtendedTemperature},
	{prefix: "/thinking ", kind: tgExtendedThinking},
	{prefix: "/translate ", kind: tgExtendedTranslate},
	{prefix: "/agent ", kind: tgExtendedAgent},
	{exact: "/regenerate", kind: tgExtendedRegenerate},
	{exact: "/whoami", kind: tgExtendedWhoAmI},
	{exact: "/errors", kind: tgExtendedErrors},
	{prefix: "/logs ", kind: tgExtendedLogs},
	{exact: "/report", kind: tgExtendedReport},
	{prefix: "/benchmark ", kind: tgExtendedBenchmark},
	{prefix: "/testmodel ", kind: tgExtendedTestModel},
	{prefix: "/research ", kind: tgExtendedResearch},
	{prefix: "/hf_search ", kind: tgExtendedHFSearch},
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
		return trCtx(ctx, "telegram.history_cleared")
	case tgExtendedSystem:
		tgConvMu.Lock()
		state.SystemPrompt = argument
		tgConvMu.Unlock()
		return trCtx(ctx, "telegram.system_prompt_updated")
	case tgExtendedModel:
		if _, isAgent := parseTiinyAgentModel(argument); isAgent && tgSenderIsNonAdmin(ctx) {
			return trCtx(ctx, "telegram.agent_model_admin_only")
		}
		tgConvMu.Lock()
		state.Model = argument
		tgConvMu.Unlock()
		return trCtx(ctx, "telegram.chat_model_set", "model", argument)
	case tgExtendedTemperature:
		return tgSetChatTemperature(ctx, state, argument)
	case tgExtendedThinking:
		return tgSetChatThinking(ctx, state, argument)
	case tgExtendedRegenerate:
		tgConvMu.Lock()
		last := state.LastPrompt
		if len(state.History) >= 2 {
			state.History = state.History[:len(state.History)-2]
		}
		tgConvMu.Unlock()
		if last == "" {
			return trCtx(ctx, "telegram.nothing_to_regenerate")
		}
		return b.tgChatWithMemory(ctx, chatID, last)
	}
	return ""
}

func tgSetChatTemperature(ctx context.Context, state *tgChatState, argument string) string {
	value := strings.ToLower(strings.TrimSpace(argument))
	var temperature float64
	if value != "default" {
		var err error
		temperature, err = strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(temperature) || temperature < 0 || temperature > 2 {
			return tgUsageFor(ctx, "/temperature")
		}
	}
	tgConvMu.Lock()
	state.Temperature, state.TemperatureSet = temperature, value != "default"
	tgConvMu.Unlock()
	return trCtx(ctx, "telegram.chat_temperature_set", "value", value)
}

func tgSetChatThinking(ctx context.Context, state *tgChatState, argument string) string {
	value := strings.ToLower(strings.TrimSpace(argument))
	if value != "on" && value != "off" && value != "default" {
		return tgUsageFor(ctx, "/thinking")
	}
	tgConvMu.Lock()
	state.Thinking, state.ThinkingSet = value == "on", value != "default"
	tgConvMu.Unlock()
	return trCtx(ctx, "telegram.chat_thinking_set", "value", value)
}

func (b *Bridge) handleTGAgentCommand(ctx context.Context, argument string) string {
	parts := strings.SplitN(argument, " ", 2)
	if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
		return tgUsageFor(ctx, "/agent")
	}
	// The bot only answers whitelisted users, who already hold admin commands.
	trace, _ := b.runAgentLoop(withAgentAdmin(ctx), parts[0], parts[1], "", "", nil)
	reply := fmt.Sprintf("[agent:%s | %s | %d tok]\n%s", trace.Agent, trace.Status, trace.TotalTokens, trace.Result)
	return reply + tgToolsUnavailableLine(ctx, trace.ToolsUnavailable)
}

// tgToolsUnavailableLine is the line under an agent reply that names the tools
// the run could not use and why, or "" when it had them all.
func tgToolsUnavailableLine(ctx context.Context, unavailable []AgentToolUnavailable) string {
	if len(unavailable) == 0 {
		return ""
	}
	entries := make([]string, 0, len(unavailable))
	for _, entry := range unavailable {
		entries = append(entries, entry.Tool+" ("+entry.Reason+")")
	}
	return "\n" + trCtx(ctx, "telegram.agent_tools_unavailable", "tools", strings.Join(entries, "; "))
}

func (b *Bridge) handleTGLocalCommand(ctx context.Context, kind tgExtendedCommandKind, argument string) string {
	switch kind {
	case tgExtendedErrors:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?level=error&format=text&limit=25", nil)
	case tgExtendedLogs:
		query := url.Values{"format": {"text"}, "limit": {"30"}, "filter": {argument}}
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs?"+query.Encode(), nil)
	case tgExtendedReport:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/logs/report", nil)
	case tgExtendedBenchmark:
		parts := strings.Fields(argument)
		if len(parts) < 2 {
			return tgUsageFor(ctx, "/benchmark")
		}
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/modeltest", map[string]any{
			"suite": parts[0], "models": strings.Split(parts[1], ","),
		})
	case tgExtendedTestModel:
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/modeltest", map[string]any{
			"suite": "smoke", "models": []string{argument},
		})
	case tgExtendedResearch:
		// The job follows the route mode of the "telegram" client, whose
		// search may leave the bridge only in auto or cloud mode.
		return b.tgLocalJSONAs(ctx, "telegram", http.MethodPost, "/router/research", map[string]any{"query": argument})
	case tgExtendedPresetList:
		return b.tgLocalJSON(ctx, http.MethodGet, "/router/presets", nil)
	case tgExtendedHFSearch:
		query := url.Values{"q": {argument}}
		return tgFormatHFSearch(ctx, b.tgLocalJSON(ctx, http.MethodGet, "/router/hf/search?"+query.Encode(), nil))
	}
	return ""
}

func tgFormatHFSearch(ctx context.Context, raw string) string {
	var result struct {
		Models *[]struct {
			ID          string `json:"id"`
			PipelineTag string `json:"pipeline_tag"`
		} `json:"models"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	if len(result.Error) > 0 && string(result.Error) != "null" {
		return raw
	}
	if result.Models == nil {
		return trCtx(ctx, "telegram.hf_search_invalid")
	}
	if len(*result.Models) == 0 {
		return trCtx(ctx, "telegram.hf_search_empty")
	}
	lines := []string{trCtx(ctx, "telegram.hf_search_results")}
	for _, model := range *result.Models {
		if model.ID == "" {
			continue
		}
		line := "- " + model.ID
		if model.PipelineTag != "" {
			line += " (" + model.PipelineTag + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 1 {
		return trCtx(ctx, "telegram.hf_search_invalid")
	}
	return strings.Join(lines, "\n")
}

func handleTGPresetUseCommand(ctx context.Context, chatID int64, name string) string {
	presetsMu.Lock()
	preset, ok := presetStore[name]
	presetsMu.Unlock()
	if !ok {
		return trCtx(ctx, "telegram.unknown_preset", "name", name)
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
	return trCtx(ctx, "telegram.preset_applied", "name", name)
}

func (b *Bridge) handleTGRouteCommand(ctx context.Context, tgClient *http.Client, chatID int64, text string) {
	if !parseAllowedUsers(b.cfg.TGAllowedUsers)[chatID] {
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.route_admin_only"))
		return
	}
	fields := strings.Fields(text)
	if len(fields) == 1 {
		route := b.routes.Get("telegram")
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.route_current", "mode", route.Mode))
		return
	}
	if len(fields) == 2 {
		route := b.routes.Get(fields[1])
		b.tgSendMessage(ctx, tgClient, chatID, trCtx(ctx, "telegram.route_for_client", "client", route.Client, "mode", route.Mode))
		return
	}
	if len(fields) > 4 {
		b.tgSendMessage(ctx, tgClient, chatID, tgUsage(ctx, "/route <client> <local|cloud|auto> [duration]"))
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

// tgCommandRequest is the body of POST /router/telegram/command.
type tgCommandRequest struct {
	ChatID int64  `json:"chat_id"`
	Text   string `json:"text"`
	// SenderAdmin false says that the caller relays a sender without admin
	// rights (tgcloud for a user). It can only lower privilege: true and a
	// missing field both keep the admin context the token gives.
	SenderAdmin *bool `json:"sender_admin"`
}

func (req tgCommandRequest) lowersPrivilege() bool {
	return req.SenderAdmin != nil && !*req.SenderAdmin
}

func (b *Bridge) handleRouterTelegramCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body tgCommandRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid JSON")
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_text", "text is required")
		return
	}
	text := tgNormalizeCommand(body.Text)
	// The reply goes back to this HTTP client, so its Accept-Language decides.
	ctx := withLang(r.Context(), i18n.langForRequest(r))
	ctx = tgWithCallerEgress(ctx, r)
	reply := map[string]any{}
	if body.lowersPrivilege() {
		// Handled as from a non-admin sender of the Go bot: admin commands
		// are refused, and tgLocalJSON and tgChatCompletion withhold agent
		// admin. The echo lets the caller tell this bridge from an older one
		// that ignores the field.
		if tgIsAdminCommand(text) {
			writeOpenAIError(w, http.StatusForbidden, "permission_error", "admin_only", trCtx(ctx, "telegram.admin_only"))
			return
		}
		ctx = tgNonAdminCommandContext(ctx)
		reply["sender_admin"] = false
	}
	reply["reply"] = b.tgRunCommandText(ctx, body.ChatID, text)
	writeJSON(w, http.StatusOK, reply)
}

// tgNonAdminCommandContext turns the admin context of the command API into the
// one the Go bot gives a sender without admin rights. The admin token already
// marked the outer request as admin, so that mark is cleared too, and no
// later grant may restore it (withoutAgentAdmin).
func tgNonAdminCommandContext(ctx context.Context) context.Context {
	privilege := agentPrivilegeFrom(ctx)
	privilege.admin = false
	ctx = withoutAgentAdmin(withAgentPrivilege(ctx, privilege))
	return context.WithValue(ctx, tgNonAdminKey{}, true)
}

// tgRunCommandText runs one command or chat message for the HTTP command API
// and returns the reply text.
func (b *Bridge) tgRunCommandText(ctx context.Context, chatID int64, text string) string {
	if usage, bare := tgCommandUsage[text]; bare {
		return tgUsage(ctx, usage)
	}
	if reply, handled := b.handleTGExtendedCommand(ctx, b.httpClient, chatID, text); handled {
		return reply
	}
	if reply, handled := b.handleTGAdminCommand(ctx, text); handled {
		return reply
	}
	return b.tgChatWithMemory(ctx, chatID, text)
}

// tgDeleteMessage deletes a message from a chat and reports whether Telegram
// confirmed it. A bot may delete a user's message in a private chat only for
// 48 hours, and in a group only as an administrator, so this can fail.
func (b *Bridge) tgDeleteMessage(ctx context.Context, tgClient *http.Client, chatID, messageID int64) bool {
	if b.cfg.TGToken == "" || messageID == 0 {
		return false
	}
	return b.tgPostJSON(ctx, tgClient, "deleteMessage", map[string]any{"chat_id": chatID, "message_id": messageID}) == nil
}

// tgSecretNote tells the sender what happened to a message that carried a
// password or a token. It never claims a deletion that Telegram refused.
func tgSecretNote(ctx context.Context, deleted bool) string {
	if deleted {
		return trCtx(ctx, "telegram.secret_message_deleted")
	}
	return trCtx(ctx, "telegram.secret_message_not_deleted")
}

// tgSecretCommands are the commands whose message carries a password or a
// token.
var tgSecretCommands = map[string]bool{"/login": true, "/dyndns": true, "/wifi_connect": true}

// tgRefuseAdminCommand answers an admin command from a sender who may not run
// it here. The refused message of a secret-bearing command would still show
// its secret to everyone in the chat, so the bot tries to delete it first and
// says whether that worked.
func (b *Bridge) tgRefuseAdminCommand(ctx context.Context, tgClient *http.Client, msg *tgMessage) {
	text := trCtx(ctx, "telegram.admin_only")
	if tgSecretCommands[tgCommandWord(msg.Text)] {
		text += "\n" + tgSecretNote(ctx, b.tgDeleteMessage(ctx, tgClient, msg.Chat.ID, msg.MessageID))
	}
	b.tgSendMessage(ctx, tgClient, msg.Chat.ID, text)
}

// tgHandleSecretCommand runs an admin command whose message carries a secret
// (/login <password>, /dyndns ... <token>). The message is deleted from the
// chat history before anything else happens.
func (b *Bridge) tgHandleSecretCommand(ctx context.Context, tgClient *http.Client, chatID, messageID int64, text string) {
	note := tgSecretNote(ctx, b.tgDeleteMessage(ctx, tgClient, chatID, messageID))
	reply, _ := b.handleTGAdminCommand(ctx, text)
	b.tgReply(ctx, tgClient, chatID, reply+"\n"+note)
}

func (b *Bridge) tgHandleWifiConnect(ctx context.Context, tgClient *http.Client, chatID, messageID int64, arg string) {
	// The message is deleted first so that the Wi-Fi password does not stay
	// in the chat history (WF2).
	note := tgSecretNote(ctx, b.tgDeleteMessage(ctx, tgClient, chatID, messageID))
	parts := strings.SplitN(arg, "|", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
		usage := tgUsage(ctx, tgCommandUsage["/wifi_connect"]+" ("+trCtx(ctx, "telegram.wifi_usage_note")+")")
		b.tgSendMessage(ctx, tgClient, chatID, usage+"\n"+note)
		return
	}
	ssid := strings.TrimSpace(parts[0])
	res := b.tgTiinyPost(ctx, "/api/v1/sys/wifi/wifi_connect", "wifi.api.tiiny", map[string]string{"wifi_name": ssid, "password": parts[1]})
	b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.wifi_connect_requested", "ssid", strconv.Quote(ssid), "result", res)+"\n"+note)
}

func (b *Bridge) tgEditMessage(ctx context.Context, tgClient *http.Client, chatID, messageID int64, text string) {
	if messageID == 0 {
		return
	}
	b.tgCallLogged(ctx, tgClient, "editMessageText", map[string]any{"chat_id": chatID, "message_id": messageID, "text": text})
}

// tgSenderKey carries the Telegram user who sent the current update.
type tgSenderKey struct{}

func withTGSender(ctx context.Context, user *tgUser) context.Context {
	if user == nil {
		return ctx
	}
	return context.WithValue(ctx, tgSenderKey{}, user.ID)
}

func tgSenderID(ctx context.Context) int64 {
	id, _ := ctx.Value(tgSenderKey{}).(int64)
	return id
}

// Commands that must be confirmed before they run. The check works on the
// canonical form of the command (single spaces), so extra whitespace cannot
// slip a destructive command past it.
var (
	tgConfirmCommands = map[string]bool{
		"/unload_all":      true,
		"/hf_unload_all":   true,
		"/clear_logs":      true,
		"/wg_setup":        true,
		"/tiiny_reboot":    true,
		"/tiiny_shutdown":  true,
		"/power off":       true,
		"/restart":         true,
		"/router_wifi off": true,
	}
	tgConfirmPrefixes = []string{"/hf_del ", "/hf_unload ", "/vault_delete ", "/download ", "/model_delete ", "/benchmark_rerun ", "/benchmark_cancel "}
)

// tgConfirmationFor returns the canonical command and whether it needs a
// confirmation.
func tgConfirmationFor(text string) (string, bool) {
	canonical := strings.Join(strings.Fields(text), " ")
	if tgConfirmCommands[canonical] {
		return canonical, true
	}
	for _, prefix := range tgConfirmPrefixes {
		if strings.HasPrefix(canonical, prefix) {
			return canonical, true
		}
	}
	return canonical, false
}

// takeConfirmation returns the pending action for a pressed Confirm button.
// It is consumed only by the chat and user it belongs to (or once expired),
// so another group member cannot confirm or burn someone else's request.
func takeConfirmation(token string, chatID, userID int64) (pendingConfirm, bool) {
	tgConfirmMu.Lock()
	defer tgConfirmMu.Unlock()
	pending, ok := tgConfirmStore[token]
	if !ok {
		return pendingConfirm{}, false
	}
	if time.Now().After(pending.ExpiresAt) {
		delete(tgConfirmStore, token)
		return pendingConfirm{}, false
	}
	if pending.ChatID != chatID || (pending.UserID != 0 && pending.UserID != userID) {
		return pendingConfirm{}, false
	}
	delete(tgConfirmStore, token)
	return pending, true
}

func tgNeedsConfirmation(text string) bool {
	_, needed := tgConfirmationFor(text)
	return needed
}
