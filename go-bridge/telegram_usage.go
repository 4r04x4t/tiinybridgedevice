package main

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// tgUsageWeekDays is how many daily buckets "/usage week" shows.
const tgUsageWeekDays = 7

// tgIsUsageWeek matches "/usage week" in any case and spacing.
func tgIsUsageWeek(text string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(text), " "), "/usage week")
}

// tgUsageWeekText lists the last seven UTC days, oldest first, one short line
// each: date, requests, local tokens and cloud tokens (input plus output).
func (b *Bridge) tgUsageWeekText(ctx context.Context) string {
	days := b.tokens.UsageHistory(usageRangeDays)
	if len(days) > tgUsageWeekDays {
		days = days[len(days)-tgUsageWeekDays:]
	}
	lines := make([]string, 0, len(days)+1)
	lines = append(lines, trCtx(ctx, "telegram.usage_week_title"))
	for _, day := range days {
		lines = append(lines, trCtx(ctx, "telegram.usage_week_line",
			"date", time.Unix(day.Start, 0).UTC().Format("2006-01-02"),
			"requests", strconv.FormatInt(day.Requests, 10),
			"local", strconv.FormatInt(day.LocalTokens, 10),
			"cloud", strconv.FormatInt(day.CloudInputTokens+day.CloudOutputTokens, 10)))
	}
	return strings.Join(lines, "\n")
}
