//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const cliStatsUsage = "stats [--days N]   (N = 1..35: daily usage of the last N days)"

// runCLIStats prints /stats as before, or with --days N the last N daily
// buckets of /stats/history as a small table. The reply is read through the
// CLI's bounded reader (cliMaxResponseBytes).
func runCLIStats(do cliRequestFunc, args []string) (cliResult, int) {
	if len(args) == 0 {
		return cliRequestResult(do, http.MethodGet, "/stats", nil)
	}
	days, ok := parseCLIStatsDays(args)
	if !ok {
		return cliResult{}, 2
	}
	code, raw, err := do(http.MethodGet, "/stats/history?range=days", nil)
	if err != nil || code >= http.StatusBadRequest {
		return cliResult{code: code, raw: raw, err: err}, -1
	}
	table, err := formatCLIDailyUsage(raw, days)
	if err != nil {
		return cliResult{code: code, err: err}, -1
	}
	return cliResult{code: code, raw: []byte(table)}, -1
}

// parseCLIStatsDays accepts exactly "--days N" or "--days=N" with N in 1..35.
func parseCLIStatsDays(args []string) (int, bool) {
	var value string
	switch {
	case len(args) == 2 && args[0] == "--days":
		value = args[1]
	case len(args) == 1 && strings.HasPrefix(args[0], "--days="):
		value = strings.TrimPrefix(args[0], "--days=")
	default:
		return 0, false
	}
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 || days > usageDayBuckets {
		return 0, false
	}
	return days, true
}

func formatCLIDailyUsage(raw []byte, days int) (string, error) {
	var history usageHistoryJSON
	if err := json.Unmarshal(raw, &history); err != nil {
		return "", fmt.Errorf("unexpected /stats/history reply: %v", err)
	}
	buckets := history.Buckets
	if len(buckets) > days {
		buckets = buckets[len(buckets)-days:]
	}
	var sb strings.Builder
	row := "%-10s  %10s  %12s  %12s  %12s  %7s\n"
	fmt.Fprintf(&sb, row, "date", "requests", "local_tokens", "cloud_input", "cloud_output", "errors")
	for _, b := range buckets {
		date := b.Start
		if start, err := time.Parse(time.RFC3339, b.Start); err == nil {
			date = start.UTC().Format("2006-01-02")
		}
		fmt.Fprintf(&sb, row, date, strconv.FormatInt(b.Requests, 10), strconv.FormatInt(b.LocalTokens, 10),
			strconv.FormatInt(b.CloudInputTokens, 10), strconv.FormatInt(b.CloudOutputTokens, 10), strconv.FormatInt(b.Errors, 10))
	}
	return sb.String(), nil
}
