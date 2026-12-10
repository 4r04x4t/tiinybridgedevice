package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func telegramUsageReply(t *testing.T, bridge *Bridge, capture *telegramCapture, user int64, lang, text string) string {
	t.Helper()
	bridge.handleTGMessage(context.Background(), capture.client(), &tgMessage{
		MessageID: 1, From: &tgUser{ID: user, LanguageCode: lang}, Chat: tgChat{ID: user}, Text: text,
	})
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(capture.all()), &payload); err != nil || payload.Text == "" {
		t.Fatalf("%s sent %q", text, capture.all())
	}
	return payload.Text
}

func usageWeekBridge(t *testing.T) (*Bridge, *telegramCapture) {
	t.Helper()
	bridge, capture, _ := newTelegramAdminBridge(t, "7")
	clock := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	bridge.tokens.now = func() time.Time { return clock }
	bridge.tokens.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage)) // outside the last 7 days
	clock = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	bridge.tokens.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	clock = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	bridge.tokens.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	bridge.tokens.RecordClientUsageFromBytes("codex", []byte(oneRequestUsage))
	bridge.tokens.RecordClientCloudUsage("claude", 11, 5)
	return bridge, capture
}

func TestTelegramUsageWeekListsTheLastSevenDays(t *testing.T) {
	bridge, capture := usageWeekBridge(t)
	// A user who is not an admin may ask: /usage is a user-level command.
	text := telegramUsageReply(t, bridge, capture, 8, "", "/usage week")
	want := strings.Join([]string{
		"Last 7 days (UTC):",
		"2026-12-04: 1 requests, 7 local tokens, 0 cloud tokens",
		"2026-12-05: 0 requests, 0 local tokens, 0 cloud tokens",
		"2026-12-06: 0 requests, 0 local tokens, 0 cloud tokens",
		"2026-12-07: 0 requests, 0 local tokens, 0 cloud tokens",
		"2026-12-08: 0 requests, 0 local tokens, 0 cloud tokens",
		"2026-12-09: 0 requests, 0 local tokens, 0 cloud tokens",
		"2026-12-10: 2 requests, 14 local tokens, 16 cloud tokens",
	}, "\n")
	if text != want {
		t.Fatalf("/usage week =\n%s\nwant\n%s", text, want)
	}
}

func TestTelegramUsageWeekIsTranslated(t *testing.T) {
	bridge, capture := usageWeekBridge(t)
	text := telegramUsageReply(t, bridge, capture, 7, "hu", "/Usage   WEEK")
	lines := strings.Split(text, "\n")
	if len(lines) != 8 || lines[0] != "Az utolsó 7 nap (UTC):" ||
		lines[7] != "2026-12-10: 2 kérés, 14 helyi token, 16 felhőtoken" {
		t.Fatalf("/usage week in Hungarian = %q", text)
	}
}

func TestTelegramUsageAloneKeepsItsTotals(t *testing.T) {
	bridge, capture := usageWeekBridge(t)
	text := telegramUsageReply(t, bridge, capture, 8, "", "/usage")
	if !strings.HasPrefix(text, "Token usage:\n- requests: 4\n") || strings.Contains(text, "Last 7 days") {
		t.Fatalf("/usage = %q", text)
	}
}
