package main

import (
	"context"
	"strings"
)

// tgUserCommands are the bot commands every allowed user may run. Every other
// slash command is an admin command, so a command added later is restricted
// until it is listed here on purpose.
var tgUserCommands = map[string]bool{
	"/start": true, "/menu": true, "/help": true, "/status": true, "/models": true, "/usage": true,
	"/vault": true, "/img": true, "/tts": true, "/web": true, "/ask": true, "/research": true,
	"/new": true, "/system": true, "/model": true, "/regenerate": true, "/whoami": true,
	"/preset": true, "/presets": true, "/donate": true,
}

// tgAdminCallbacks are inline-button actions that expose admin information.
var tgAdminCallbacks = map[string]bool{"menu:logs": true}

// tgCommandWord returns the lower-case command of a message ("/logs" for
// "/Logs@my_bot error"), or "" when the text is not a command.
func tgCommandWord(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return ""
	}
	word, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	return word
}

func tgIsAdminCommand(text string) bool {
	word := tgCommandWord(text)
	return word != "" && !tgUserCommands[word]
}

// tgIsAdminUser reports whether an allowed user may run admin commands. With
// TELEGRAM_ADMIN_USERS set, only the users listed there (who must also be
// allowed) are admins. Without it every allowed user is an admin, which is
// how the bot behaved before the list existed.
func (b *Bridge) tgIsAdminUser(userID int64) bool {
	if userID == 0 || !parseAllowedUsers(b.cfg.TGAllowedUsers)[userID] {
		return false
	}
	if strings.TrimSpace(b.cfg.TGAdminUsers) == "" {
		return true
	}
	return parseAllowedUsers(b.cfg.TGAdminUsers)[userID]
}

// tgAdminAllowed reports whether the sender of the current update may run an
// admin command in this chat: the sender must be an admin and the chat must
// be their private chat, so replies with logs, settings or keys are never
// posted to a group.
func (b *Bridge) tgAdminAllowed(ctx context.Context, chatID int64) bool {
	sender := tgSenderID(ctx)
	return sender == chatID && b.tgIsAdminUser(sender)
}
