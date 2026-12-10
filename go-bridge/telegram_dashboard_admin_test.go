package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// tgDashboardRecorder keeps the last dashboard (text and keyboard) each chat
// was sent, whether as a new message or as an edit.
type tgDashboardRecorder struct {
	mu     sync.Mutex
	byChat map[int64]string
}

func (r *tgDashboardRecorder) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			ChatID int64 `json:"chat_id"`
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &body)
		if strings.HasSuffix(req.URL.Path, "/sendMessage") || strings.HasSuffix(req.URL.Path, "/editMessageText") {
			r.mu.Lock()
			if r.byChat == nil {
				r.byChat = map[int64]string{}
			}
			r.byChat[body.ChatID] = string(raw)
			r.mu.Unlock()
		}
		return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":61}}`), nil
	})}
}

func (r *tgDashboardRecorder) dashboard(chatID int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byChat[chatID]
}

func logTelegramTestError(t *testing.T, line string) {
	t.Helper()
	globalLogBuf.Clear()
	t.Cleanup(globalLogBuf.Clear)
	_, _ = globalLogBuf.Write([]byte(line + "\n"))
}

// Logs are admin-only, so the dashboard that every allowed user gets must not
// carry the last error log line or the Logs button.
func TestTelegramDashboardShowsLogsOnlyToAdmins(t *testing.T) {
	const marker = "upstream error marker-for-admins-only"
	for _, pass := range []string{"new dashboard", "edited dashboard"} {
		t.Run(pass, func(t *testing.T) {
			useTelegramDashboardState(t)
			logTelegramTestError(t, marker)
			bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "7,8", TGAdminUsers: "7"})
			recorder := &tgDashboardRecorder{}
			if pass == "edited dashboard" {
				storeDashboardState(7, 61, "an older text")
				storeDashboardState(8, 61, "an older text")
			}

			bridge.tgRefreshDashboards(context.Background(), recorder.client())

			admin, user := recorder.dashboard(7), recorder.dashboard(8)
			if !strings.Contains(admin, marker) || !strings.Contains(admin, `"callback_data":"menu:logs"`) {
				t.Fatalf("the admin's dashboard lost the last error or the Logs button: %s", admin)
			}
			if user == "" || !strings.Contains(user, "Tiiny status") || !strings.Contains(user, `"callback_data":"menu:status"`) {
				t.Fatalf("the user's dashboard is missing or incomplete: %s", user)
			}
			if strings.Contains(user, marker) || strings.Contains(user, "Last error") || strings.Contains(user, "menu:logs") {
				t.Fatalf("a user who is not an admin was shown log content: %s", user)
			}
		})
	}
}

func TestTelegramDashboardWithoutAnAdminListTreatsEveryUserAsAdmin(t *testing.T) {
	const marker = "upstream error marker-for-everyone"
	useTelegramDashboardState(t)
	logTelegramTestError(t, marker)
	bridge := newRouteTestBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "7,8"})
	recorder := &tgDashboardRecorder{}

	bridge.tgRefreshDashboards(context.Background(), recorder.client())

	for _, chat := range []int64{7, 8} {
		if got := recorder.dashboard(chat); !strings.Contains(got, marker) || !strings.Contains(got, "menu:logs") {
			t.Fatalf("chat %d: %s", chat, got)
		}
	}
}
