package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type telegramCapture struct {
	mu     sync.Mutex
	bodies []string
}

func (c *telegramCapture) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(req.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, string(raw))
		c.mu.Unlock()
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
	})}
}

func (c *telegramCapture) all() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.bodies, "\n")
}

func clearTelegramConfirms(t *testing.T) {
	t.Helper()
	reset := func() {
		tgConfirmMu.Lock()
		tgConfirmStore = map[string]pendingConfirm{}
		tgConfirmMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func TestTelegramDestructiveCommandsAlwaysAskFirst(t *testing.T) {
	cases := []struct {
		text      string
		canonical string
	}{
		{"/unload_all", "/unload_all"},
		{"/clear_logs", "/clear_logs"},
		{"/vault_delete source-1", "/vault_delete source-1"},
		{"/download owner/model", "/download owner/model"},
		{"/model_delete owner/model", "/model_delete owner/model"},
		{"/benchmark_rerun mtest_1", "/benchmark_rerun mtest_1"},
		{"/benchmark_cancel mtest_1", "/benchmark_cancel mtest_1"},
		{"/router_wifi off", "/router_wifi off"},
		{"/router_wifi  off", "/router_wifi off"},
		{"/router_wifi\toff", "/router_wifi off"},
		{"/power   off", "/power off"},
		{"/tiiny_shutdown", "/tiiny_shutdown"},
		{"/hf_del some-model", "/hf_del some-model"},
		{"/hf_del   some-model", "/hf_del some-model"},
		{"/wg_setup", "/wg_setup"},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			clearTelegramConfirms(t)
			capture := &telegramCapture{}
			bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", TGToken: "telegram-token", TGAllowedUsers: "7", Timeout: time.Second})
			bridge.httpClient = telegramDeviceTestClient()

			bridge.handleTGMessage(context.Background(), capture.client(), &tgMessage{
				MessageID: 5, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Text: tc.text,
			})

			tgConfirmMu.Lock()
			var pending []pendingConfirm
			for _, p := range tgConfirmStore {
				pending = append(pending, p)
			}
			tgConfirmMu.Unlock()
			if len(pending) != 1 || pending[0].Command != tc.canonical || pending[0].UserID != 7 || pending[0].ChatID != 7 {
				t.Fatalf("pending confirmations = %+v, want one for %q by user 7", pending, tc.canonical)
			}
			if !strings.Contains(capture.all(), `"callback_data":"cfm:`) {
				t.Fatalf("no confirmation keyboard was sent: %s", capture.all())
			}
		})
	}
}

func TestTelegramConfirmationBelongsToTheRequester(t *testing.T) {
	clearTelegramConfirms(t)
	capture := &telegramCapture{}
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", TGToken: "telegram-token", TGAllowedUsers: "7,8", Timeout: time.Second})
	const group = int64(-1000123)
	tgConfirmMu.Lock()
	tgConfirmStore["group-confirm"] = pendingConfirm{ChatID: group, UserID: 7, Command: "/route codex auto", ExpiresAt: time.Now().Add(time.Minute)}
	tgConfirmMu.Unlock()
	press := func(user int64) {
		bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
			ID: "cb", From: &tgUser{ID: user}, Message: &tgMessage{MessageID: 9, Chat: tgChat{ID: group}}, Data: "cfm:group-confirm",
		})
	}

	press(8)
	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("another group member confirmed the requester's action: route = %q", got)
	}
	tgConfirmMu.Lock()
	_, stillPending := tgConfirmStore["group-confirm"]
	tgConfirmMu.Unlock()
	if !stillPending {
		t.Fatalf("a wrong user's press consumed the requester's confirmation")
	}

	press(7)
	if got := bridge.routes.Get("codex").Mode; got != routeModeAuto {
		t.Fatalf("the requester could not confirm: route = %q", got)
	}
}

func TestTelegramWireGuardSetupRunsOnlyAfterConfirmation(t *testing.T) {
	clearTelegramConfirms(t)
	bridge, fake, client := newTGCommandBridge(t)
	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/wg_setup",
	})
	_, calls := fake.Take()
	if len(calls) != 0 {
		t.Fatalf("setup ran before confirmation: %q", calls)
	}
	var token string
	tgConfirmMu.Lock()
	for id := range tgConfirmStore {
		token = id
	}
	tgConfirmMu.Unlock()
	if token == "" {
		t.Fatal("no confirmation requested")
	}
	bridge.handleTGCallbackQuery(context.Background(), client, &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: tgTestChat}, Message: &tgMessage{Chat: tgChat{ID: tgTestChat}}, Data: "cfm:" + token,
	})
	sent, calls := fake.Take()
	assertCalls(t, calls, []string{`bridge POST /router/vpn {"action":"setup_server","address":"10.66.66.1/24","listen_port":51820}`})
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], `"served"`) {
		t.Fatalf("setup result not sent: %q", sent)
	}
}
