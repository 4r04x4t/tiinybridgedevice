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
// Each entry starts with the command it documents.
var tgHelpSections = []struct {
	key      string
	commands []string
}{
	{"telegram.help.general", []string{"/start", "/menu", "/help", "/whoami", "/about", "/donate"}},
	{"telegram.help.chat", []string{"/new", "/system <prompt>", "/model <id>", "/temperature <0..2|default>", "/thinking <on|off|default>", "/regenerate", "/presets", "/preset use <name>"}},
	{"telegram.help.status", []string{"/status", "/health", "/selftest", "/logs [filter]", "/errors", "/disconnects", "/clear_logs", "/report", "/usage", "/router", "/npu", "/sysstatus", "/sysinfo"}},
	{"telegram.help.devices", []string{"/devices", "/use_device <ip>"}},
	{"telegram.help.models", []string{"/models", "/running", "/load <id>", "/download <owner/repo>", "/model_delete <id>", "/unload <id>", "/unload_all", "/interrupt", "/autostart [id|off]", "/testmodel <id>", "/benchmark <suite> <model1,model2>", "/benchmark_runs", "/benchmark_results <run_id>", "/benchmark_rerun <run_id>", "/benchmark_cancel <run_id>"}},
	{"telegram.help.routing", []string{"/route [client [local|cloud|auto] [duration]]"}},
	{"telegram.help.hf", []string{"/hf_search <query>", "/hf_files <owner/repo>", "/hf_inspect <owner/repo> [toolkit=id] [model=id]", "/hf_import <owner/repo> [toolkit=id] [model=id]", "/hf_jobs", "/hf_toolkits", "/hf_models", "/hf_ps", "/hf_mem", "/hf_load <id> [keep_alive]", "/hf_unload <id>", "/hf_unload_all", "/hf_pull <hf.co/...>", "/hf_del <id>", "/hf_ask <model> <prompt>"}},
	{"telegram.help.config", []string{"/client_config <codex|claude|opencode> [model]"}},
	{"telegram.help.media", []string{"/ask <p>", "/translate <hu|en> <text>", "/web <q>", "/research <topic>", "/img <p>", "/tts <text>", "/agent <name> <task>", "/embed <text>"}},
	{"telegram.help.vault", []string{"/login <pw>", "/vault <q>", "/vault_files", "/vault_delete <source_id>"}},
	{"telegram.help.apps", []string{"/apps", "/webapp_start <name>", "/webapp_stop <name>", "/power [on|off]", "/tiiny_reboot", "/tiiny_shutdown"}},
	{"telegram.help.network", []string{"/wifi_status", "/wifi_scan", "/wifi_connect <ssid>|<pw>", "/router_wifi <on|off>"}},
	{"telegram.help.vpn", []string{"/vpn", "/wg_setup", "/wg_peer [name] <client_pubkey>", "/dyndns <duckdns|dynv6|off> <domain> <token>"}},
	{"telegram.help.settings", []string{"/settings", "/set <key> <val>", "/restart"}},
}

// tgHelpCommands returns the commands of a section that the reader may run:
// all of them for an admin, the user-level ones for everybody else.
func tgHelpCommands(commands []string, admin bool) []string {
	if admin {
		return commands
	}
	var allowed []string
	for _, command := range commands {
		if tgUserCommands[tgCommandWord(command)] {
			allowed = append(allowed, command)
		}
	}
	return allowed
}

// tgHelpText lists the commands the sender may run. A sender who is not an
// admin in this chat is shown only the user-level commands.
func tgHelpText(ctx context.Context) string {
	lines := []string{trCtx(ctx, "telegram.help.title")}
	for _, section := range tgHelpSections {
		commands := tgHelpCommands(section.commands, !tgSenderIsNonAdmin(ctx))
		if len(commands) == 0 {
			continue
		}
		line := trCtx(ctx, section.key) + ": " + strings.Join(commands, " ")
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
