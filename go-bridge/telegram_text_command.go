package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// tgCommandReply runs a command that answers with one text and needs no
// Telegram message, keyboard or confirmation. The bot (handleTGMessage) and
// the HTTP command API (tgRunCommandText) share it, so a command added here
// works in both.
func (b *Bridge) tgCommandReply(ctx context.Context, tgClient *http.Client, chatID int64, text string) (string, bool) {
	if reply, handled := b.tgTextCommand(ctx, text); handled {
		return reply, true
	}
	if reply, handled := b.handleTGExtendedCommand(ctx, tgClient, chatID, text); handled {
		return reply, true
	}
	return b.handleTGAdminCommand(ctx, text)
}

func (b *Bridge) tgTextCommand(ctx context.Context, text string) (string, bool) {
	if tgIsUsageWeek(text) {
		return b.tgUsageWeekText(ctx), true
	}
	switch text {
	case "/help", "/start", "/menu":
		// The bot answers /start and /menu with buttons before it gets here.
		return tgHelpText(ctx), true
	case "/status":
		return b.tgFetchStatus(ctx), true
	case "/models":
		return b.tgFetchModels(ctx), true
	case "/usage":
		return b.tgUsageText(ctx), true
	case "/interrupt":
		return b.tgInterruptAll(ctx), true
	}
	// Any white space ends the command word: a question may start on a new line.
	word := tgCommandWord(text)
	argument := strings.TrimSpace(strings.TrimPrefix(text, word))
	if argument == "" {
		return "", false
	}
	switch word {
	case "/load":
		return b.tgLoadModel(ctx, argument), true
	case "/unload":
		return b.tgControlModel(ctx, argument, "stop"), true
	case "/vault":
		return b.tgVaultQuery(ctx, argument), true
	case "/web":
		return b.tgWebChat(ctx, argument), true
	case "/ask":
		return b.tgChat(ctx, argument), true
	}
	return "", false
}

func (b *Bridge) tgUsageText(ctx context.Context) string {
	snap := b.tokens.Snapshot()
	return fmt.Sprintf(
		trCtx(ctx, "telegram.usage_stats_title")+"\n- requests: %d\n- prompt_tokens: %d\n- completion_tokens: %d\n- total_tokens: %d\n- trimmed_requests: %d",
		snap["requests_total"], snap["prompt_tokens"], snap["completion_tokens"], snap["total_tokens"], snap["trimmed_requests"],
	)
}

// tgConfirmedReply runs a confirmed command, given in its canonical form (see
// tgConfirmationFor), and returns the reply. The HTTP command API calls it
// directly: the holder of its admin token has confirmed on its own side.
func (b *Bridge) tgConfirmedReply(ctx context.Context, cmd string) (string, bool) {
	switch cmd {
	case "/unload_all":
		return b.tgUnloadAll(ctx), true
	case "/router_wifi off":
		return b.tgLocalJSON(ctx, http.MethodPost, "/router/wifi", map[string]any{"enabled": false, "confirm": wifiOffConfirmation}), true
	}
	return b.handleTGAdminCommand(ctx, cmd)
}

func (b *Bridge) tgUnloadAll(ctx context.Context) string {
	base := b.activeDeviceURL()
	if base == nil {
		return trCtx(ctx, "telegram.no_device")
	}
	c, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/models/unload_all", base.Host, []byte("{}"))
	return fmt.Sprintf("unload_all -> http=%d err=%v %s", c, err, strings.TrimSpace(string(raw)))
}
