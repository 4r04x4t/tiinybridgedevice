package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTGExtendedCommandMatrix(t *testing.T) {
	stubTelegramLocalAPI(t)
	bridge := newRouteTestBridge(t, Config{})
	bridge.httpClient = telegramTestClient()
	chatID := int64(900001)
	t.Cleanup(func() {
		tgConvMu.Lock()
		delete(tgConvStore, chatID)
		tgConvMu.Unlock()
	})

	commands := []string{
		"/new",
		"/system Be concise",
		"/model local-model",
		"/agent name",
		"/regenerate",
		"/whoami",
		"/errors",
		"/logs timeout",
		"/report",
		"/benchmark smoke model-a,model-b",
		"/testmodel model-a",
		"/research local systems",
		"/preset list",
		"/presets",
		"/preset use coder",
		"/preset use missing",
		"/benchmark smoke",
	}
	for _, command := range commands {
		t.Run(strings.ReplaceAll(command, " ", "_"), func(t *testing.T) {
			reply, handled := bridge.handleTGExtendedCommand(context.Background(), bridge.httpClient, chatID, command)
			if !handled || reply == "" {
				t.Fatalf("command %q reply=%q handled=%v", command, reply, handled)
			}
		})
	}
	state := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	defer tgConvMu.Unlock()
	if state.Model == "" || state.SystemPrompt == "" {
		t.Fatalf("command state = %#v", state)
	}
}

func TestTGAdminCommandMatrix(t *testing.T) {
	stubTelegramLocalAPI(t)
	bridge := newRouteTestBridge(t, Config{})
	bridge.httpClient = telegramTestClient()
	commands := []string{
		"/about",
		"/donate",
		"/health",
		"/selftest",
		"/logs",
		"/router",
		"/npu",
		"/sysstatus",
		"/hf_models",
		"/hf_del hf.co/org/model:tag",
		"/hf_ask hf.co/org/model explain",
		"/client_config codex local-model",
		"/power",
		"/power on",
		"/running",
		"/sysinfo",
		"/apps",
		"/webapp_start app",
		"/webapp_stop app",
		"/tiiny_reboot",
		"/tiiny_shutdown",
		"/autostart",
		"/vault_files",
		"/embed hello",
		"/wifi_status",
		"/wifi_scan",
		"/wifi_connect lab|test-password",
		"/router_wifi status",
		"/router_wifi on",
		"/vpn",
		"/wg_setup",
		"/wg_peer laptop",
		"/dyndns duckdns example.invalid token",
		"/dyndns too-short",
		"/settings",
		"/set unknown value",
	}
	for _, command := range commands {
		t.Run(strings.ReplaceAll(command, " ", "_"), func(t *testing.T) {
			reply, handled := bridge.handleTGAdminCommand(context.Background(), command)
			if !handled {
				t.Fatalf("command was not handled: %q", command)
			}
			if reply == "" && command != "/logs" {
				t.Fatalf("command returned empty reply: %q", command)
			}
		})
	}
	if reply, handled := bridge.handleTGAdminCommand(context.Background(), "/not-a-command"); handled || reply != "" {
		t.Fatalf("unknown command = %q, %v", reply, handled)
	}
}

func TestTGMessageDispatchMatrix(t *testing.T) {
	stubTelegramLocalAPI(t)
	bridge := newRouteTestBridge(t, Config{})
	client := telegramTestClient()
	bridge.httpClient = client
	commands := []string{
		"/menu",
		"/help",
		"/status",
		"/models",
		"/usage",
		"/route",
		"/unload_all",
		"/interrupt",
		"/vault question",
		"/unknown",
		"/errors",
		"plain message",
	}
	for _, command := range commands {
		bridge.handleTGMessage(context.Background(), client, &tgMessage{
			MessageID: 1,
			Chat:      tgChat{ID: 900002},
			Text:      command,
		})
	}
}

func telegramTestClient() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"data":[],"running":[],"choices":[{"message":{"content":"reply"}}]}`)),
			Request:    req,
		}, nil
	})}
}
