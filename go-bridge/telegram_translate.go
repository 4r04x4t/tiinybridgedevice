package main

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

func (b *Bridge) tgTranslate(ctx context.Context, chatID int64, argument string) string {
	split := strings.IndexFunc(argument, unicode.IsSpace)
	if split < 0 {
		return tgUsageFor(ctx, "/translate")
	}
	languages := map[string]string{"hu": "Hungarian", "en": "English"}
	language := languages[strings.ToLower(argument[:split])]
	text := strings.TrimSpace(argument[split:])
	if language == "" || text == "" {
		return tgUsageFor(ctx, "/translate")
	}
	prompt := fmt.Sprintf("Translate the following text accurately into %s (only output the translation):\n\n%s", language, text)
	return b.tgConversationCompletion(ctx, chatID, prompt, false)
}
