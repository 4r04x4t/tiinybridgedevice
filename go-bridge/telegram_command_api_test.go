package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// runTelegramCommandAPI posts one command as tgcloud does for an admin and
// returns the reply text.
func runTelegramCommandAPI(t *testing.T, bridge *Bridge, text string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"chat_id": tgTestChat, "text": text, "sender_admin": true})
	rec := postTelegramCommand(bridge, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d: %s", text, rec.Code, rec.Body.String())
	}
	var out struct {
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v in %s", text, err, rec.Body.String())
	}
	return out.Reply
}

// The tgcloud Mini App (Load and Unload), its menu buttons and its approved
// commands reach the bridge as POST /router/telegram/command. Each must run as
// in the Go bot; the chat model must not get the command text as a prompt and
// answer as if it had obeyed.
func TestTelegramCommandAPIRunsTheBotCommands(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	running := deviceCall("GET", tgTestDevice, "/api/v1/models/running")
	cases := []tgReplyCase{
		{command: "/load model-a", replyHas: []string{"model-a", "ready"}, calls: []string{running, running}},
		{command: "/unload model-a", replyHas: []string{served("POST", "/api/v1/models/model-a/stop")},
			calls: []string{deviceCall("POST", tgTestDevice, "/api/v1/models/model-a/stop")}},
		{command: "/unload_all", replyHas: []string{"unload_all -> http=200"},
			calls: []string{deviceCall("POST", tgTestDevice, "/api/v1/models/unload_all {}")}},
		// The bridge turns its Wi-Fi off only with the confirm field.
		{command: "/router_wifi off", replyHas: []string{served("POST", "/router/wifi")},
			calls: []string{bridgeCall("POST", `/router/wifi {"confirm":"`+wifiOffConfirmation+`","enabled":false}`)}},
		{command: "/tiiny_reboot", replyHas: []string{served("POST", "/api/v1/sys/reboot/")},
			calls: []string{deviceCall("POST", tgTestDevice, "/api/v1/sys/reboot/ {}")}},
		{command: "/status", replyHas: []string{"reachable (HTTP 200)"},
			calls: []string{deviceCall("GET", tgTestOpenAI, "/v1/models"), deviceCall("GET", tgTestDevice, "/api/v1/npu/status")}},
		{command: "/models", replyHas: []string{"- model-a"}, calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/models")}},
		{command: "/usage", replyHas: []string{"Token usage:", "- requests: 0"}},
		{command: "/usage week", replyHas: []string{"requests"}},
		{command: "/interrupt", replyHas: []string{"interrupt_all -> HTTP 200"},
			calls: []string{deviceCall("POST", tgTestDevice, "/api/v1/models/interrupt_all {}")}},
		{command: "/vault question", replyHas: []string{served("GET", "/kb/query")},
			calls: []string{deviceCall("GET", "kb.tiiny.local", "/kb/query?question=question")}},
		{command: "/help", replyHas: []string{"Tiiny Bridge Bot Commands", "/status"}},
		// The bot answers these two with buttons, which an HTTP reply cannot carry.
		{command: "/start", replyHas: []string{"Tiiny Bridge Bot Commands"}},
		{command: "/menu", replyHas: []string{"Tiiny Bridge Bot Commands"}},
		{command: "/unknown", reply: "Unknown command. Send /help or /menu"},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(strings.TrimPrefix(tc.command, "/"), " ", "_"), func(t *testing.T) {
			reply := runTelegramCommandAPI(t, bridge, tc.command)
			sent, calls := fake.Take()
			assertTGReply(t, tc, reply)
			assertCalls(t, calls, tc.calls)
			if len(sent) != 0 {
				t.Fatalf("the command API sent Telegram messages itself: %q", sent)
			}
		})
	}
}

// /ask and plain text are for the model, also when a line break follows the
// command word, as in a question pasted below it. A route change still needs
// the confirmation that only the bot can ask for.
func TestTelegramCommandAPIChatAndRouteChange(t *testing.T) {
	bridge, _, _ := newTGCommandBridge(t)
	for _, text := range []string{"/ask what is up", "/ask\nwhat is up", "plain message"} {
		if reply := runTelegramCommandAPI(t, bridge, text); reply != "model answer" {
			t.Errorf("%q: reply = %q, want the model's answer", text, reply)
		}
	}
	reply := runTelegramCommandAPI(t, bridge, "/route codex cloud")
	if mode := bridge.routes.Get("codex").Mode; mode != routeModeLocal || !strings.Contains(reply, "Unknown command") {
		t.Fatalf("/route over the API: mode = %q, reply = %q", mode, reply)
	}
}
