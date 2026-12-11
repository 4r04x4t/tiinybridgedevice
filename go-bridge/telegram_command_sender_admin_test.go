package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postTelegramCommand sends POST /router/telegram/command with the admin
// token from a LAN peer, as tgcloud does over its tunnel.
func postTelegramCommand(bridge *Bridge, body string) *httptest.ResponseRecorder {
	return authTestRequest(bridge, http.MethodPost, "/router/telegram/command", body, "admin-token", lanTestRemoteAddr)
}

// The command API acts with the admin token. A caller that relays a user
// without admin rights (tgcloud) says so with "sender_admin": false, and the
// bridge then withholds agent admin as it does for the Go bot's own users.
func TestTelegramCommandAPISenderAdminFalseWithholdsAgentAdmin(t *testing.T) {
	cases := []struct {
		name      string
		field     string
		wantRoute string
	}{
		{"field missing keeps today's admin context", ``, routeModeAuto},
		{"sender_admin true cannot raise anything", `,"sender_admin":true`, routeModeAuto},
		{"sender_admin false withholds agent admin", `,"sender_admin":false`, routeModeLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
			useTelegramChatModel(t, 8, "tiiny-agent:router-helper")

			rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"please switch codex to the cloud"`+tc.field+`}`)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if got := bridge.routes.Get("codex").Mode; got != tc.wantRoute {
				t.Fatalf("route = %q, want %q; reply: %s", got, tc.wantRoute, rec.Body.String())
			}
		})
	}
}

// /regenerate reruns the chat through tgChatWithMemory: the same rule holds.
func TestTelegramCommandAPISenderAdminFalseRegenerateRunsWithoutAdmin(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	useTelegramChatModel(t, 8, "tiiny-agent:router-helper")
	state := getOrCreateTGChatState(8)
	tgConvMu.Lock()
	state.LastPrompt = "please switch codex to the cloud"
	tgConvMu.Unlock()

	rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"/regenerate","sender_admin":false}`)

	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("/regenerate for a non-admin ran an agent as admin: route = %q; reply: %s", got, rec.Body.String())
	}
}

func TestTelegramCommandAPISenderAdminFalseCannotPickAgentModels(t *testing.T) {
	forgetTelegramChats(t, 8)
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})

	rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"/model tiiny-agent:router-helper","sender_admin":false}`)

	if tgChatModel(8) != "" || !strings.Contains(rec.Body.String(), "only be selected by a bot admin") {
		t.Fatalf("model = %q, reply: %s", tgChatModel(8), rec.Body.String())
	}
}

// Admin commands are refused for a non-admin sender before anything runs,
// as the Go bot refuses them in handleTGMessage.
func TestTelegramCommandAPISenderAdminFalseRefusesAdminCommands(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	calls := 0
	tgServeLocalOverride = func(*Bridge, http.ResponseWriter, *http.Request) { calls++ }
	t.Cleanup(func() { tgServeLocalOverride = nil })

	for _, text := range []string{"/logs", "/Restart@my_bot", "/load", "/hf_del some-model", "/hf_search model", "/hf_load hf.co/org/model", "/hf_ps", "/hf_mem", "/hf_unload_all"} {
		rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"`+text+`","sender_admin":false}`)
		assertOpenAIErrorReply(t, rec, http.StatusForbidden, "admin_only")
	}
	if calls != 0 {
		t.Fatalf("a refused admin command still reached %d bridge handler(s)", calls)
	}
}

// The reply says that the privilege was lowered, so a caller can tell a
// bridge that knows the field from an older one that ignores it.
func TestTelegramCommandAPISenderAdminFalseIsEchoed(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	for body, want := range map[string]any{
		`{"chat_id":8,"text":"/whoami","sender_admin":false}`: false,
		`{"chat_id":8,"text":"/whoami"}`:                      nil,
		`{"chat_id":8,"text":"/whoami","sender_admin":true}`:  nil,
	} {
		rec := postTelegramCommand(bridge, body)
		var reply map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply["reply"] != "chat_id=8" {
			t.Fatalf("%s: reply = %s (%v)", body, rec.Body.String(), err)
		}
		if got, ok := reply["sender_admin"]; (want == nil && ok) || (want != nil && got != want) {
			t.Fatalf("%s: sender_admin = %v (present %v), want %v", body, got, ok, want)
		}
	}
}

func TestTelegramCommandAPIRejectsANonBooleanSenderAdmin(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	rec := postTelegramCommand(bridge, `{"chat_id":8,"text":"/whoami","sender_admin":"false"}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_json")
}

// /research starts its job through tgLocalJSON: for a non-admin sender that
// in-process call says that no admin privilege may be derived from it.
func TestTelegramCommandAPISenderAdminFalseResearchWithholdsAgentAdmin(t *testing.T) {
	bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token"})
	var withheld []bool
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
		flag, _ := r.Context().Value(agentAdminWithheldKey{}).(bool)
		withheld = append(withheld, flag && !agentPrivilegeFrom(r.Context()).admin)
		writeJSON(w, http.StatusOK, map[string]any{"id": "job-1"})
	}
	t.Cleanup(func() { tgServeLocalOverride = nil })

	postTelegramCommand(bridge, `{"chat_id":8,"text":"/research a topic","sender_admin":false}`)
	postTelegramCommand(bridge, `{"chat_id":8,"text":"/research a topic"}`)

	if len(withheld) != 2 || !withheld[0] || withheld[1] {
		t.Fatalf("admin withheld per call = %v, want [true false]", withheld)
	}
}
