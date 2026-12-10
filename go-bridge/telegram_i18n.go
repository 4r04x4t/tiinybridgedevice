package main

import (
	"context"
	"fmt"
	"strings"
)

// tgLangContext selects the reply language for one Telegram sender from the
// language_code of their client, falling back to the bridge default.
func tgLangContext(ctx context.Context, user *tgUser) context.Context {
	code := ""
	if user != nil {
		code = user.LanguageCode
	}
	return withLang(ctx, i18n.langForTelegram(code))
}

// tgUsage renders a usage hint. The command syntax is not translatable and
// may contain "<" and ">", which catalog texts must not.
func tgUsage(ctx context.Context, syntax string) string {
	return trCtx(ctx, "telegram.usage", "usage", syntax)
}

// tgErrText renders an error value like fmt's %v does, including "<nil>".
func tgErrText(err error) string {
	return fmt.Sprint(err)
}

// tgHelpSections pairs a translatable heading with its fixed command list.
var tgHelpSections = []struct {
	key      string
	commands string
}{
	{"telegram.help.status", "/status /health /selftest /logs /router /npu /sysstatus /sysinfo"},
	{"telegram.help.devices", "/devices /use_device <ip>"},
	{"telegram.help.models", "/models /running /load <id> /unload <id> /unload_all /interrupt /autostart [id|off]"},
	{"telegram.help.routing", "/route [client [local|cloud|auto] [duration]]"},
	{"telegram.help.hf", "/hf_models /hf_pull <hf.co/...> /hf_del <id> /hf_ask <model> <prompt>"},
	{"telegram.help.config", "/client_config <codex|claude|opencode> [model]"},
	{"telegram.help.media", "/ask <p> /web <q> /img <p> /tts <text> /embed <text>"},
	{"telegram.help.vault", "/login <pw> /vault <q> /vault_files"},
	{"telegram.help.apps", "/apps /webapp_start <name> /webapp_stop <name> /power [on|off] /tiiny_reboot /tiiny_shutdown"},
	{"telegram.help.network", "/wifi_status /wifi_scan /wifi_connect <ssid>|<pw> /router_wifi <on|off>"},
	{"telegram.help.vpn", "/vpn /wg_setup /wg_peer [name] /dyndns <duckdns|dynv6|off> <domain> <token>"},
	{"telegram.help.settings", "/settings /set <key> <val> /restart"},
}

func tgHelpText(ctx context.Context) string {
	lines := []string{trCtx(ctx, "telegram.help.title")}
	for _, section := range tgHelpSections {
		line := trCtx(ctx, section.key) + ": " + section.commands
		if section.key == "telegram.help.media" {
			line += " (" + trCtx(ctx, "telegram.help.media_hint") + ")"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// tgForwardKindText names a forwarded item's kind in the reply language.
func tgForwardKindText(ctx context.Context, kind string) string {
	key := "telegram.forward.kind." + kind
	if text := trCtx(ctx, key); text != key {
		return text
	}
	return kind
}

// tgStateText translates a short status word of the pinned dashboard, which
// is not addressed to one sender and therefore uses the bridge default.
func tgStateText(lang string, when bool, yes, no string) string {
	if when {
		return tr(lang, "telegram.state."+yes)
	}
	return tr(lang, "telegram.state."+no)
}

func tgMenuButton(ctx context.Context, name, callbackData string) tgInlineButton {
	return tgInlineButton{Text: trCtx(ctx, "telegram.menu."+name), CallbackData: callbackData}
}
