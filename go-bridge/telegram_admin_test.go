package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTelegramAdminBridge(t *testing.T, admins string) (*Bridge, *telegramCapture, *atomic.Int32) {
	t.Helper()
	clearTelegramConfirms(t)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: "127.0.0.1:1", TGToken: "telegram-token", TGAllowedUsers: "7,8", TGAdminUsers: admins, Timeout: time.Second,
	})
	var deviceCalls atomic.Int32
	inner := telegramDeviceTestClient()
	bridge.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deviceCalls.Add(1)
		return inner.Transport.RoundTrip(req)
	})
	return bridge, &telegramCapture{}, &deviceCalls
}

func sendTelegramText(bridge *Bridge, capture *telegramCapture, user, chat int64, text string) {
	bridge.handleTGMessage(context.Background(), capture.client(), &tgMessage{
		MessageID: 1, From: &tgUser{ID: user}, Chat: tgChat{ID: chat}, Text: text,
	})
}

func pendingTelegramConfirms() int {
	tgConfirmMu.Lock()
	defer tgConfirmMu.Unlock()
	return len(tgConfirmStore)
}

func TestTelegramAdminCommandsNeedAnAdmin(t *testing.T) {
	const adminOnly = "only for bot admins"
	commands := []string{
		"/unload_all", "/tiiny_reboot", "/hf_del some-model", "/load some-model", "/unload some-model", "/download owner/model", "/model_delete owner/model",
		"/route codex auto", "/interrupt", "/logs error", "/errors", "/disconnects", "/clear_logs", "/report", "/wg_setup", "/vault_delete abc",
		"/router_wifi on", "/use_device 192.168.1.2", "/agent web hello", "/benchmark smoke a,b", "/benchmark_runs", "/benchmark_results mtest_1", "/benchmark_rerun mtest_1", "/benchmark_cancel mtest_1",
		"/hf_pull hf.co/a/b", "/hf_load hf.co/a/b", "/hf_unload hf.co/a/b", "/hf_unload_all",
		"/hf_ps", "/hf_mem", "/wifi_connect ssid|pw", "/command_added_later",
		"/hf_import owner/model", "/hf_inspect owner/model", "/hf_files owner/model", "/hf_jobs", "/hf_toolkits",
	}
	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			bridge, capture, deviceCalls := newTelegramAdminBridge(t, "7")

			sendTelegramText(bridge, capture, 8, 8, command)

			if !strings.Contains(capture.all(), adminOnly) {
				t.Fatalf("non-admin got no admin-only reply: %s", capture.all())
			}
			if pendingTelegramConfirms() != 0 || deviceCalls.Load() != 0 || bridge.routes.Get("codex").Mode != routeModeLocal {
				t.Fatalf("non-admin command had an effect: confirms=%d device calls=%d", pendingTelegramConfirms(), deviceCalls.Load())
			}
		})
	}
}

func TestTelegramUserCommandsStayOpenToAllowedUsers(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	for _, command := range []string{"/help", "/menu", "/whoami", "/new", "/donate"} {
		sendTelegramText(bridge, capture, 8, 8, command)
	}
	if strings.Contains(capture.all(), "only for bot admins") {
		t.Fatalf("a user-level command was refused: %s", capture.all())
	}
}

func TestTelegramAdminRules(t *testing.T) {
	t.Run("admin in a private chat", func(t *testing.T) {
		bridge, capture, _ := newTelegramAdminBridge(t, "7")
		sendTelegramText(bridge, capture, 7, 7, "/unload_all")
		if pendingTelegramConfirms() != 1 {
			t.Fatalf("admin command was not accepted: %s", capture.all())
		}
	})
	t.Run("admin in a group chat", func(t *testing.T) {
		bridge, capture, _ := newTelegramAdminBridge(t, "7")
		sendTelegramText(bridge, capture, 7, -1000555, "/unload_all")
		if pendingTelegramConfirms() != 0 || !strings.Contains(capture.all(), "only for bot admins") {
			t.Fatalf("admin command was accepted in a group chat: %s", capture.all())
		}
	})
	t.Run("without an admin list every allowed user is an admin", func(t *testing.T) {
		bridge, capture, _ := newTelegramAdminBridge(t, "")
		sendTelegramText(bridge, capture, 8, 8, "/unload_all")
		if pendingTelegramConfirms() != 1 {
			t.Fatalf("allowed user lost admin commands although no admin list is set: %s", capture.all())
		}
	})
	t.Run("an admin must also be an allowed user", func(t *testing.T) {
		bridge := newRouteTestBridge(t, Config{TGAllowedUsers: "7", TGAdminUsers: "7,99"})
		if !bridge.tgIsAdminUser(7) || bridge.tgIsAdminUser(99) || bridge.tgIsAdminUser(0) {
			t.Fatalf("admin membership is wrong")
		}
	})
	t.Run("admin-only menu button", func(t *testing.T) {
		bridge, capture, deviceCalls := newTelegramAdminBridge(t, "7")
		bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
			ID: "cb", From: &tgUser{ID: 8}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: 8}}, Data: "menu:logs",
		})
		if !strings.Contains(capture.all(), "only for bot admins") || deviceCalls.Load() != 0 {
			t.Fatalf("non-admin opened the logs from the menu: %s", capture.all())
		}
	})
}

func TestTelegramCommandWord(t *testing.T) {
	cases := map[string]string{
		"/logs error": "/logs", "/Logs@my_bot error": "/logs", "  /help  ": "/help", "hello": "", "": "", "/": "/",
	}
	for text, want := range cases {
		if got := tgCommandWord(text); got != want {
			t.Errorf("tgCommandWord(%q) = %q, want %q", text, got, want)
		}
	}
}
