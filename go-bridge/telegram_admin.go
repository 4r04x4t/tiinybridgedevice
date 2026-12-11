package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// tgUserCommands are the bot commands every allowed user may run. Every other
// slash command is an admin command, so a command added later is restricted
// until it is listed here on purpose.
var tgUserCommands = map[string]bool{
	"/start": true, "/menu": true, "/help": true, "/status": true, "/models": true, "/usage": true,
	"/vault": true, "/img": true, "/tts": true, "/web": true, "/ask": true, "/research": true, "/translate": true,
	"/new": true, "/system": true, "/model": true, "/temperature": true, "/thinking": true, "/regenerate": true, "/whoami": true,
	"/preset": true, "/presets": true, "/donate": true, "/about": true,
}

// tgAdminCallbacks are inline-button actions that expose admin information or
// lead to an admin command. The menu shows them only to admins.
var tgAdminCallbacks = map[string]bool{"menu:logs": true, "menu:bench": true}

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

// tgNonAdminKey marks the context of an update whose sender may not use admin
// rights in the chat it came from.
type tgNonAdminKey struct{}

// tgUpdateContext prepares the context of one update: the reply language,
// the sender, and a mark when the sender is not an admin in this chat.
func (b *Bridge) tgUpdateContext(ctx context.Context, from *tgUser, chatID int64) context.Context {
	ctx = withTGSender(tgLangContext(ctx, from), from)
	if !b.tgAdminAllowed(ctx, chatID) {
		ctx = context.WithValue(ctx, tgNonAdminKey{}, true)
	}
	return ctx
}

// tgSenderIsNonAdmin reports whether ctx belongs to a Telegram update from a
// sender without admin rights. A context that is not from an update at all
// (the admin API behind POST /router/telegram/command) is not restricted,
// unless its caller sent "sender_admin": false.
func tgSenderIsNonAdmin(ctx context.Context) bool {
	nonAdmin, _ := ctx.Value(tgNonAdminKey{}).(bool)
	return nonAdmin
}

const maxTelegramUserIDDigits = 19

// normalizeTelegramUserList checks a comma-separated list of Telegram user
// IDs (positive whole numbers) and returns it without spaces. An empty list
// is valid.
func normalizeTelegramUserList(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	parts := strings.Split(raw, ",")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || len(part) > maxTelegramUserIDDigits || strings.Trim(part, "0123456789") != "" {
			return "", fmt.Errorf("admin_users must be Telegram user IDs (numbers) separated by commas")
		}
		parts[i] = part
	}
	return strings.Join(parts, ","), nil
}

// telegramUsersMissingFrom returns the IDs in list that are not in allowed.
func telegramUsersMissingFrom(list, allowed string) []string {
	allowedSet := parseAllowedUsers(allowed)
	var missing []string
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if id, err := strconv.ParseInt(part, 10, 64); err == nil && !allowedSet[id] {
			missing = append(missing, part)
		}
	}
	return missing
}

// tgDeviceAddress checks the argument of /use_device. The bridge sends the
// device token to the selected address, so only a bare IP address from a
// private, link-local or CGNAT (100.64.0.0/10, used by VPNs) range is
// accepted: no host name, no port, no public or loopback address. It returns
// the address in the form a URL host needs.
func tgDeviceAddress(text string) (string, bool) {
	ip := net.ParseIP(strings.TrimSpace(text))
	if ip == nil {
		return "", false
	}
	ip4 := ip.To4()
	cgnat := ip4 != nil && ip4[0] == 100 && ip4[1]&0xC0 == 64
	if !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !cgnat {
		return "", false
	}
	if ip4 != nil {
		return ip4.String(), true
	}
	return "[" + ip.String() + "]", true
}

func (b *Bridge) tgUseDevice(ctx context.Context, argument string) string {
	address, ok := tgDeviceAddress(argument)
	if !ok {
		return trCtx(ctx, "telegram.device_ip_rejected", "ip", argument)
	}
	if err := b.applyDiscoveredDevice(address, "usb"); err != nil {
		return trCtx(ctx, "telegram.select_error", "error", err.Error())
	}
	return trCtx(ctx, "telegram.device_switched", "ip", address)
}
