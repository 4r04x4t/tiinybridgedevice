package main

import (
	"context"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

// tgNormalizeCommand returns the text of a message with its command word in
// canonical form: lower case and without the "@botname" suffix that Telegram
// adds in groups ("/Load@my_bot Model-A" becomes "/load Model-A"). The
// arguments are not changed, and text that is not a command is only trimmed.
func tgNormalizeCommand(text string) string {
	text = strings.TrimSpace(text)
	word := tgCommandWord(text)
	if word == "" {
		return text
	}
	return word + text[len(strings.Fields(text)[0]):]
}

// tgCommandUsage is the syntax of the commands that need an argument. Such a
// command sent bare, as Telegram does when it is tapped in the command menu,
// is answered with this hint instead of "unknown command".
var tgCommandUsage = map[string]string{
	"/ask":           "/ask <question>",
	"/web":           "/web <query>",
	"/research":      "/research <topic>",
	"/img":           "/img <prompt>",
	"/tts":           "/tts <text>",
	"/vault":         "/vault <question>",
	"/embed":         "/embed <text>",
	"/system":        "/system <prompt>",
	"/model":         "/model <id>",
	"/preset":        "/preset list | /preset use <name>",
	"/preset use":    "/preset use <name>",
	"/agent":         "/agent <name> <task>",
	"/benchmark":     "/benchmark <smoke|multilingual|coding|reasoning> <model1,model2>",
	"/testmodel":     "/testmodel <id>",
	"/load":          "/load <id>",
	"/unload":        "/unload <id>",
	"/use_device":    "/use_device <ip>",
	"/hf_pull":       "/hf_pull <hf.co/owner/repo>",
	"/hf_del":        "/hf_del <id>",
	"/hf_ask":        "/hf_ask <hf.co/model> <prompt>",
	"/client_config": "/client_config <codex|claude|opencode> [model]",
	"/webapp_start":  "/webapp_start <name>",
	"/webapp_stop":   "/webapp_stop <name>",
	"/login":         "/login <password>",
	"/wifi_connect":  "/wifi_connect <ssid>|<password>",
	"/router_wifi":   "/router_wifi <on|off|status>",
	"/dyndns":        "/dyndns <duckdns|dynv6|off> <domain> <token>",
	"/set":           "/set <idle_unload_minutes|max_output_tokens|max_context_chars|default_model|web_tools|tiinyos_compat|lan_passthrough|offline_mode|tls_auto> <value>",
}

// tgUsageFor renders the usage hint of a command from tgCommandUsage.
func tgUsageFor(ctx context.Context, command string) string {
	return tgUsage(ctx, tgCommandUsage[command])
}

// The command menu is registered once at start, within a budget, and with a
// separate list for a bounded number of admin chats.
const (
	tgMaxAdminCommandChats = 32
	tgCommandSetupBudget   = 30 * time.Second
)

// tgMenuCommands are the commands shown in Telegram's command menu, in order.
// Those that are not user-level are shown in admin chats only.
var tgMenuCommands = []string{"menu", "status", "models", "ask", "research", "benchmark", "logs", "donate"}

// tgMenuCommandList builds the command menu. It is not addressed to one
// sender, so it uses the bridge default language.
func tgMenuCommandList(admin bool) []map[string]string {
	lang := i18n.defaultLanguage()
	var commands []map[string]string
	for _, name := range tgMenuCommands {
		if admin || tgUserCommands["/"+name] {
			commands = append(commands, map[string]string{"command": name, "description": tr(lang, "telegram.command."+name)})
		}
	}
	return commands
}

// tgAdminChats returns the private chats of the admins in ascending order (a
// user's private chat has the ID of the user), at most
// tgMaxAdminCommandChats.
func (b *Bridge) tgAdminChats() []int64 {
	var chats []int64
	for userID := range parseAllowedUsers(b.cfg.TGAllowedUsers) {
		if b.tgIsAdminUser(userID) {
			chats = append(chats, userID)
		}
	}
	sort.Slice(chats, func(i, j int) bool { return chats[i] < chats[j] })
	return chats[:min(len(chats), tgMaxAdminCommandChats)]
}

// tgSetMyCommands registers the command menu with Telegram: the user-level
// commands for everyone, and the full list for the private chat of each
// admin, where the admin commands work.
func (b *Bridge) tgSetMyCommands(ctx context.Context, tgClient *http.Client) {
	if b.cfg.TGToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, tgCommandSetupBudget)
	defer cancel()
	b.tgRegisterCommands(ctx, tgClient, map[string]any{"commands": tgMenuCommandList(false)})
	for _, chatID := range b.tgAdminChats() {
		b.tgRegisterCommands(ctx, tgClient, map[string]any{
			"commands": tgMenuCommandList(true),
			"scope":    map[string]any{"type": "chat", "chat_id": chatID},
		})
	}
}

func (b *Bridge) tgRegisterCommands(ctx context.Context, tgClient *http.Client, payload map[string]any) {
	if err := b.tgPostJSON(ctx, tgClient, "setMyCommands", payload); err != nil {
		log.Printf("[telegram] setMyCommands failed: %s", scrubSecrets(err.Error()))
	}
}
