package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// alertRecorder is a fake Telegram Bot API that records the chat of every
// sendMessage call.
type alertRecorder struct {
	mu    sync.Mutex
	chats []int64
	texts []string
}

func (a *alertRecorder) handler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&payload)
	if strings.HasSuffix(r.URL.Path, "/sendMessage") {
		a.mu.Lock()
		a.chats = append(a.chats, payload.ChatID)
		a.texts = append(a.texts, payload.Text)
		a.mu.Unlock()
	}
	_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
}

// waitChats waits until at least want messages arrived, then a short while
// longer so that a message that should not be sent has time to show up.
func (a *alertRecorder) waitChats(t *testing.T, want int) []int64 {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		got := len(a.chats)
		a.mu.Unlock()
		if got >= want {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	a.mu.Lock()
	defer a.mu.Unlock()
	chats := append([]int64(nil), a.chats...)
	sort.Slice(chats, func(i, j int) bool { return chats[i] < chats[j] })
	return chats
}

func newAlertTestBridge(t *testing.T, allowed, admins string) (*Bridge, *alertRecorder) {
	t.Helper()
	recorder := &alertRecorder{}
	server := httptest.NewServer(http.HandlerFunc(recorder.handler))
	t.Cleanup(server.Close)
	useTestTelegramAPI(t, server.URL)
	bridge := newRouteTestBridge(t, Config{
		TGToken:        "test-telegram-token",
		TGAllowedUsers: allowed,
		TGAdminUsers:   admins,
	})
	bridge.httpClient = server.Client()
	return bridge, recorder
}

func TestBridgeAlertGoesOnlyToAdminChats(t *testing.T) {
	cases := []struct {
		name, allowed, admins string
		want                  []int64
	}{
		{"admin list set", "7,8,9", "8", []int64{8}},
		{"admin must also be allowed", "7,8", "8,99", []int64{8}},
		{"no admin list means every allowed user", "7,8", "", []int64{7, 8}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, recorder := newAlertTestBridge(t, tc.allowed, tc.admins)
			bridge.sendBridgeAlert("auth-lockout", "Bridge auth lockout: 203.0.113.20")
			got := recorder.waitChats(t, len(tc.want))
			if len(got) != len(tc.want) {
				t.Fatalf("alert chats = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("alert chats = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
