package main

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramMenuShowsAdminButtonsOnlyToAdmins(t *testing.T) {
	cases := []struct {
		name       string
		user, chat int64
		text       string
		wantAdmin  bool
	}{
		{"admin in private chat", 7, 7, "/menu", true},
		{"admin start greeting", 7, 7, "/start", true},
		{"non-admin in private chat", 8, 8, "/menu", false},
		{"non-admin start greeting", 8, 8, "/start", false},
		{"admin in a group", 7, -100, "/menu", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, capture, _ := newTelegramAdminBridge(t, "7")
			sendTelegramText(bridge, capture, tc.user, tc.chat, tc.text)
			sent := capture.all()
			if !strings.Contains(sent, "menu:status") || !strings.Contains(sent, "menu:donate") {
				t.Fatalf("menu lacks the user buttons: %s", sent)
			}
			for _, adminButton := range []string{"menu:logs", "menu:bench"} {
				if strings.Contains(sent, adminButton) != tc.wantAdmin {
					t.Fatalf("%s shown = %v, want %v: %s", adminButton, !tc.wantAdmin, tc.wantAdmin, sent)
				}
			}
		})
	}
}

func TestTelegramBenchmarkButtonIsAdminOnly(t *testing.T) {
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
		ID: "cq", From: &tgUser{ID: 8}, Message: &tgMessage{Chat: tgChat{ID: 8}}, Data: "menu:bench",
	})
	sent := capture.all()
	if !strings.Contains(sent, "only for bot admins") || strings.Contains(sent, "/benchmark") {
		t.Fatalf("non-admin benchmark button reply = %s", sent)
	}
}
