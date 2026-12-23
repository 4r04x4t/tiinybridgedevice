package main

import (
	"io"
	"regexp"
	"strings"
)

// Secrets can reach log lines and error texts through request URLs: net/http
// wraps transport failures in *url.Error, whose message contains the full URL.
// Telegram API URLs carry the bot token in the path and DynDNS update URLs
// carry the account token in the query.
var (
	telegramURLToken = regexp.MustCompile(`(api\.telegram\.org/(?:file/)?bot|/bot[0-9]+:)[^/\s"'\\]+`)
	secretQueryValue = regexp.MustCompile(`(?i)\b(token|access_token|api_key|apikey|key|password|passwd|secret)=[^&\s"'\\]+`)
)

// scrubSecrets removes token-bearing URL parts from text that is about to be
// logged or stored in a status field.
func scrubSecrets(text string) string {
	text = telegramURLToken.ReplaceAllString(text, "${1}[redacted]")
	return secretQueryValue.ReplaceAllString(text, "${1}=[redacted]")
}

// scrubTelegramURLs removes only the bot token from Telegram API URLs. It is
// used for chat messages, where "key=value" text must stay intact.
func scrubTelegramURLs(text string) string {
	return telegramURLToken.ReplaceAllString(text, "${1}[redacted]")
}

// scrubbingWriter applies scrubSecrets to everything written through it.
type scrubbingWriter struct {
	dst io.Writer
}

func (w scrubbingWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.dst, scrubSecrets(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

const minScrubbedSecretLen = 8

// scrubOwnSecrets replaces the bridge's own configured secrets wherever they
// appear literally. Unlike scrubSecrets it never touches ordinary text, so it
// is safe for chat messages that may legitimately contain "key=value".
func (b *Bridge) scrubOwnSecrets(text string) string {
	secrets := []string{
		b.cfg.TGToken, b.cfg.TGWebhookSecret, b.dynDNSSettings().token, b.cfg.BridgeToken, b.cfg.KioskToken,
		b.cfg.TiinyAPIKey, b.cfg.TiinyPassword, b.savedDevicePassword(), b.cfg.OpenWebUIPassword, b.cfg.OpenWebUIBootstrapPassword,
		b.cfg.CloudOpenAIAPIKey, b.cfg.CloudAnthropicAPIKey,
	}
	for _, secret := range secrets {
		if len(secret) >= minScrubbedSecretLen {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}
