package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTelegramWebhookDispatchesCallbackQueries(t *testing.T) {
	var telegramCalls atomic.Int32
	previousClient := newTelegramHTTPClient
	newTelegramHTTPClient = func() *http.Client {
		return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			telegramCalls.Add(1)
			return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":1}}`), nil
		})}
	}
	t.Cleanup(func() { newTelegramHTTPClient = previousClient })

	bridge := newRouteTestBridge(t, Config{
		DeviceIP:        "127.0.0.1:1",
		TGToken:         "telegram-token",
		TGWebhookSecret: "hook-secret",
		TGAllowedUsers:  "7",
		Timeout:         2 * time.Second,
	})
	// The handler saves the route file in the background; it must be done
	// before the test's directory is removed.
	t.Cleanup(func() {
		waitFor(t, "the update handlers to end", func() bool { return len(tgUpdateSlots)+len(tgControlSlots) == 0 })
	})
	tgConfirmMu.Lock()
	tgConfirmStore["webhook-allowed"] = pendingConfirm{ChatID: 7, Command: "/route codex auto", ExpiresAt: time.Now().Add(time.Minute)}
	tgConfirmStore["webhook-stranger"] = pendingConfirm{ChatID: 8, Command: "/route other auto", ExpiresAt: time.Now().Add(time.Minute)}
	tgConfirmMu.Unlock()
	t.Cleanup(func() {
		tgConfirmMu.Lock()
		delete(tgConfirmStore, "webhook-allowed")
		delete(tgConfirmStore, "webhook-stranger")
		tgConfirmMu.Unlock()
	})

	post := func(userID, token string) int {
		body := `{"update_id":1,"callback_query":{"id":"cb","from":{"id":` + userID + `},"message":{"message_id":2,"chat":{"id":` + userID + `}},"data":"cfm:` + token + `"}}`
		req := httptest.NewRequest(http.MethodPost, "/telegram/webhook", strings.NewReader(body))
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "hook-secret")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := post("8", "webhook-stranger"); code != http.StatusOK {
		t.Fatalf("webhook status for a stranger = %d", code)
	}
	if code := post("7", "webhook-allowed"); code != http.StatusOK {
		t.Fatalf("webhook status = %d", code)
	}
	deadline := time.Now().Add(3 * time.Second)
	for bridge.routes.Get("codex").Mode != routeModeAuto && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := bridge.routes.Get("codex").Mode; got != routeModeAuto {
		t.Fatalf("confirmed callback did nothing in webhook mode: codex route = %q", got)
	}
	if got := bridge.routes.Get("other").Mode; got != routeModeLocal {
		t.Fatalf("callback from a non-whitelisted user changed a route: %q", got)
	}
	if telegramCalls.Load() == 0 {
		t.Fatalf("no Telegram API call was made through the injected client")
	}
}
