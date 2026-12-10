package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// newTelegramLocalBridge returns a bridge whose outgoing HTTP client refuses
// every request, as a socket does when the bridge does not listen on
// 127.0.0.1:11435, and counts the attempts.
func newTelegramLocalBridge(t *testing.T, cfg Config) (*Bridge, *atomic.Int32) {
	t.Helper()
	clearTelegramConfirms(t)
	cfg.TGToken, cfg.TGAllowedUsers = "telegram-token", "7"
	bridge := newRouteTestBridge(t, cfg)
	var dialled atomic.Int32
	bridge.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		dialled.Add(1)
		return nil, errors.New("connection refused")
	})}
	return bridge, &dialled
}

func TestTelegramLocalCommandsNeedNoSocket(t *testing.T) {
	cases := map[string]Config{
		"open bridge":            {ListenAddr: "192.168.8.1:18080"},
		"with an admin token":    {ListenAddr: "192.168.8.1:18080", BridgeToken: "bridge-admin-placeholder"},
		"default listen address": {},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			bridge, dialled := newTelegramLocalBridge(t, cfg)
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, 7, 7, "/settings")

			if !strings.Contains(capture.all(), "idle_unload_minutes") {
				t.Fatalf("/settings did not reach the bridge's own handler: %s", capture.all())
			}
			if dialled.Load() != 0 {
				t.Fatalf("/settings opened %d connections, want an in-process call", dialled.Load())
			}
		})
	}
}

func TestTelegramLocalMenuAndExtendedCommandsNeedNoSocket(t *testing.T) {
	bridge, dialled := newTelegramLocalBridge(t, Config{ListenAddr: "192.168.8.1:18080", BridgeToken: "bridge-admin-placeholder"})
	_, _ = globalLogBuf.Write([]byte("local-command-marker line for the logs menu\n"))
	capture := &telegramCapture{}

	bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: 7}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: 7}}, Data: "menu:logs",
	})
	sendTelegramText(bridge, capture, 7, 7, "/presets")

	if !strings.Contains(capture.all(), "local-command-marker") || !strings.Contains(capture.all(), "presets") {
		t.Fatalf("logs menu or /presets did not reach the bridge: %s", capture.all())
	}
	if strings.Contains(capture.all(), "connection refused") || strings.Contains(capture.all(), "unauthorized") || dialled.Load() != 0 {
		t.Fatalf("local command failed (connections=%d): %s", dialled.Load(), capture.all())
	}
}

func TestTelegramClientConfigNamesTheRealListenPort(t *testing.T) {
	bridge, _ := newTelegramLocalBridge(t, Config{ListenAddr: "0.0.0.0:18080"})
	capture := &telegramCapture{}

	sendTelegramText(bridge, capture, 7, 7, "/client_config codex")

	if !strings.Contains(capture.all(), ":18080") || strings.Contains(capture.all(), "11435") {
		t.Fatalf("client config does not point at the bridge's own port: %s", capture.all())
	}
}

func TestTelegramLocalReplyIsBoundedAndNeverPanics(t *testing.T) {
	bridge, _ := newTelegramLocalBridge(t, Config{})
	line := strings.Repeat("bounded-reply-filler ", 10) + "\n"
	for i := 0; i < 200; i++ {
		_, _ = globalLogBuf.Write([]byte(line))
	}

	reply := bridge.tgLocalJSON(context.Background(), http.MethodGet, "/router/logs?format=text", nil)
	if len(reply) == 0 || len(reply) > tgMaxLocalReplyBytes {
		t.Fatalf("local reply has %d bytes, limit is %d", len(reply), tgMaxLocalReplyBytes)
	}

	broken := bridge.tgLocalJSON(context.Background(), http.MethodGet, "/router/logs?filter=a\x7fb", nil)
	if !strings.HasPrefix(broken, "Error: ") {
		t.Fatalf("a path that is not a URL gave %q, want an error text", broken)
	}
}

// stubTelegramLocalAPI answers every in-process bridge call of a bot command
// with a canned reply and records the calls. Tests that walk whole command
// tables use it: the real admin handlers behind commands such as /wg_setup
// or /router_wifi change system settings.
func stubTelegramLocalAPI(t *testing.T) *[]string {
	t.Helper()
	calls := &[]string{}
	previous := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"ok":true,"stub":"local bridge api"}`))
	}
	t.Cleanup(func() { tgServeLocalOverride = previous })
	return calls
}

func TestTelegramCommandTablesCanRunWithoutTheRealAdminAPI(t *testing.T) {
	calls := stubTelegramLocalAPI(t)
	bridge, dialled := newTelegramLocalBridge(t, Config{BridgeToken: "bridge-admin-placeholder"})

	reply, handled := bridge.handleTGAdminCommand(context.Background(), "/wg_setup")

	if !handled || !strings.Contains(reply, "local bridge api") || dialled.Load() != 0 {
		t.Fatalf("reply=%q handled=%v connections=%d", reply, handled, dialled.Load())
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /router/vpn" {
		t.Fatalf("in-process calls = %v", *calls)
	}
}
