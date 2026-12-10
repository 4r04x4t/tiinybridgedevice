package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func tgChatModel(chatID int64) string {
	state := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	defer tgConvMu.Unlock()
	return state.Model
}

func forgetTelegramChats(t *testing.T, chats ...int64) {
	t.Helper()
	reset := func() {
		tgConvMu.Lock()
		for _, chat := range chats {
			delete(tgConvStore, chat)
		}
		tgConvMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func TestTelegramAgentModelsAreForAdminsOnly(t *testing.T) {
	const group = int64(-1000777)
	cases := []struct {
		name         string
		user, chat   int64
		model        string
		wantSelected bool
	}{
		{"non-admin, agent model", 8, 8, "tiiny-agent:router-helper", false},
		{"non-admin, agent model in other case", 8, 8, "Tiiny-Agent:router-helper", false},
		{"non-admin, default agent", 8, 8, "tiiny-agent", false},
		{"non-admin, ordinary model", 8, 8, "chat-model", true},
		{"admin in a private chat", 7, 7, "tiiny-agent:router-helper", true},
		{"admin in a group", 7, group, "tiiny-agent:router-helper", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forgetTelegramChats(t, 7, 8, group)
			bridge, capture, _ := newTelegramAdminBridge(t, "7")

			sendTelegramText(bridge, capture, tc.user, tc.chat, "/model "+tc.model)

			selected := tgChatModel(tc.chat) == tc.model
			if selected != tc.wantSelected {
				t.Fatalf("model selected = %v, want %v; bot said: %s", selected, tc.wantSelected, capture.all())
			}
			if refused := strings.Contains(capture.all(), "only be selected by a bot admin"); refused == tc.wantSelected {
				t.Fatalf("refusal sent = %v for a selection that was accepted = %v: %s", refused, tc.wantSelected, capture.all())
			}
		})
	}
	if hungarian := tr("hu", "telegram.agent_model_admin_only"); hungarian == tr("en", "telegram.agent_model_admin_only") {
		t.Fatalf("the refusal has no Hungarian text")
	}
}

// The admin API behind POST /router/telegram/command has no Telegram sender
// and keeps selecting any model.
func TestTelegramCommandAPIStillSelectsAgentModels(t *testing.T) {
	forgetTelegramChats(t, 7)
	bridge, _, _ := newTelegramAdminBridge(t, "7")
	reply, handled := bridge.handleTGExtendedCommand(context.Background(), bridge.httpClient, 7, "/model tiiny-agent:web")
	if !handled || tgChatModel(7) != "tiiny-agent:web" {
		t.Fatalf("reply = %q handled = %v model = %q", reply, handled, tgChatModel(7))
	}
}

// newTelegramAgentBridge has an agent that changes a route (an admin-only
// tool) as soon as it is asked anything, and a bot with admin 7 and user 8.
func newTelegramAgentBridge(t *testing.T, cfg Config) *Bridge {
	t.Helper()
	cfg.TGToken, cfg.TGAllowedUsers, cfg.TGAdminUsers = "telegram-token", "7,8", "7"
	bridge, _ := newScriptedAgentBridge(t, cfg,
		toolCallReply("route_set", `{"client":"codex","mode":"auto"}`), contentReply("route changed"))
	bridge.agents.Upsert(AgentDefinition{Name: "router-helper", Model: "m", Tools: []string{"route_set"}})
	return bridge
}

func useTelegramChatModel(t *testing.T, chatID int64, model string) {
	t.Helper()
	forgetTelegramChats(t, chatID)
	state := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	state.Model = model
	tgConvMu.Unlock()
}

// However an agent model got into a chat (a preset, an admin's /model in a
// group), a sender who is not an admin must not run it with admin rights.
func TestTelegramChatOfANonAdminRunsAgentsWithoutAdminPrivilege(t *testing.T) {
	configs := map[string]Config{
		"admin token configured": {BridgeToken: "admin-token"},
		"open bridge":            {},
	}
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			bridge := newTelegramAgentBridge(t, cfg)
			useTelegramChatModel(t, 8, "tiiny-agent:router-helper")
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 8, 8, "please switch codex to the cloud")

			if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
				t.Fatalf("a non-admin's chat message ran an agent with admin privilege: route = %q; bot said: %s", got, capture.all())
			}
		})
	}
}

func TestTelegramChatOfAnAdminKeepsAdminPrivilegeForAgents(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	useTelegramChatModel(t, 7, "tiiny-agent:router-helper")
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "please switch codex to the cloud")

	if got := bridge.routes.Get("codex").Mode; got != routeModeAuto {
		t.Fatalf("an admin's agent run lost its privilege: route = %q; bot said: %s", got, capture.all())
	}
}

// The mark cannot be undone further down: no later grant in the same request
// gives the run admin privilege.
func TestAgentAdminCanBeWithheldFromAContext(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	req := newInternalRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer admin-token")
	req = req.WithContext(withoutAgentAdmin(req.Context()))
	bridge.markAgentPrivilege(req)
	if agentPrivilegeFrom(req.Context()).admin || agentPrivilegeFrom(withAgentAdmin(req.Context())).admin {
		t.Fatalf("a request made on behalf of a non-admin gained admin privilege")
	}
}
