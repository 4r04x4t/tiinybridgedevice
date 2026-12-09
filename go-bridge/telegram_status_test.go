package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTelegramDashboardIsPinnedAndEditedOnlyOnChange(t *testing.T) {
	var sends, edits, pins atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			sends.Add(1)
			if _, ok := body["reply_markup"].(map[string]any); !ok {
				t.Error("dashboard keyboard missing")
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":91}}`))
		case strings.HasSuffix(r.URL.Path, "/pinChatMessage"):
			pins.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			edits.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":91}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oldBase := telegramAPIBase
	telegramAPIBase = server.URL
	tgDashboardMu.Lock()
	tgDashboards = map[int64]tgDashboardState{}
	tgDashboardMu.Unlock()
	t.Cleanup(func() {
		telegramAPIBase = oldBase
		tgDashboardMu.Lock()
		tgDashboards = map[int64]tgDashboardState{}
		tgDashboardMu.Unlock()
	})

	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		TGToken:        "test-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	if err := bridge.tgUpsertDashboard(context.Background(), client, 42, "status one"); err != nil {
		t.Fatal(err)
	}
	if err := bridge.tgUpsertDashboard(context.Background(), client, 42, "status one"); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 1 || pins.Load() != 1 || edits.Load() != 0 {
		t.Fatalf("unchanged send/edit/pin = %d/%d/%d", sends.Load(), edits.Load(), pins.Load())
	}
	if err := bridge.tgUpsertDashboard(context.Background(), client, 42, "status two"); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 1 || pins.Load() != 1 || edits.Load() != 1 {
		t.Fatalf("changed send/edit/pin = %d/%d/%d", sends.Load(), edits.Load(), pins.Load())
	}
}
