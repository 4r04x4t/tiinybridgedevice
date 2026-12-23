package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type ModelLeaderboardRow struct {
	Model             string  `json:"model"`
	Prompts           int     `json:"prompts"`
	Passed            int     `json:"passed"`
	PassRate          float64 `json:"pass_rate"`
	AverageLatencyMS  float64 `json:"average_latency_ms"`
	AverageTokensPerS float64 `json:"average_tokens_per_sec"`
	Errors            int     `json:"errors"`
	BestPassRate      bool    `json:"best_pass_rate"`
	BestTokensPerS    bool    `json:"best_tokens_per_sec"`
	BestLatency       bool    `json:"best_latency"`
}

type ModelTestRegression struct {
	Model           string   `json:"model"`
	PassRateDelta   float64  `json:"pass_rate_delta"`
	TokensPerSDelta float64  `json:"tokens_per_sec_delta"`
	LatencyMSDelta  float64  `json:"latency_ms_delta"`
	NewFailures     []string `json:"new_failures"`
}

func snapshotModelTestRun(run *ModelTestRun) ModelTestRun {
	modelTestMu.Lock()
	defer modelTestMu.Unlock()
	snapshot := *run
	snapshot.Models = append([]string(nil), run.Models...)
	snapshot.Results = append([]ModelTestResult(nil), run.Results...)
	return snapshot
}

func (b *Bridge) rerunModelTestRun(w http.ResponseWriter, r *http.Request, previous *ModelTestRun) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed")
		return
	}
	snapshot := snapshotModelTestRun(previous)
	prompts := append([]ModelTestPrompt(nil), snapshot.prompts...)
	if len(prompts) == 0 {
		prompts = append(prompts, builtinTestSuites[snapshot.Suite]...)
	}
	timeout := snapshot.timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	run, err := b.beginModelTestRun(r.Context(), snapshot.Models, snapshot.Suite, prompts, timeout)
	if err != nil {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "modeltest_busy", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"run_id":   run.ID,
		"baseline": snapshot.ID,
		"status":   "running",
	})
}

func (b *Bridge) writeModelTestRegression(w http.ResponseWriter, r *http.Request, currentRun *ModelTestRun) {
	baselineID := strings.TrimSpace(r.URL.Query().Get("baseline"))
	modelTestMu.Lock()
	baseline, ok := modelTestRuns[baselineID]
	modelTestMu.Unlock()
	if baselineID == "" || !ok {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "baseline_not_found", "baseline query parameter must name an existing run")
		return
	}
	current := snapshotModelTestRun(currentRun)
	base := snapshotModelTestRun(baseline)
	writeJSON(w, http.StatusOK, map[string]any{
		"run_id":     current.ID,
		"baseline":   base.ID,
		"regression": compareModelTestRuns(&current, &base),
	})
}

func buildModelLeaderboard(run *ModelTestRun, sortKey string) []ModelLeaderboardRow {
	byModel := make(map[string]*ModelLeaderboardRow)
	latencyTotal := make(map[string]float64)
	speedTotal := make(map[string]float64)
	for _, result := range run.Results {
		row := byModel[result.Model]
		if row == nil {
			row = &ModelLeaderboardRow{Model: result.Model}
			byModel[result.Model] = row
		}
		row.Prompts++
		if result.Passed {
			row.Passed++
		}
		if result.Error != "" || result.Status >= 400 {
			row.Errors++
		}
		latencyTotal[result.Model] += float64(result.LatencyMS)
		speedTotal[result.Model] += result.TokensPerSec
	}
	rows := make([]ModelLeaderboardRow, 0, len(byModel))
	for _, row := range byModel {
		if row.Prompts > 0 {
			row.PassRate = float64(row.Passed) / float64(row.Prompts)
			row.AverageLatencyMS = latencyTotal[row.Model] / float64(row.Prompts)
			row.AverageTokensPerS = speedTotal[row.Model] / float64(row.Prompts)
		}
		rows = append(rows, *row)
	}
	markLeaderboardBest(rows)
	sortLeaderboard(rows, sortKey)
	return rows
}

func markLeaderboardBest(rows []ModelLeaderboardRow) {
	if len(rows) == 0 {
		return
	}
	bestPass, bestSpeed := -1.0, -1.0
	bestLatency := 1e30
	for _, row := range rows {
		if row.PassRate > bestPass {
			bestPass = row.PassRate
		}
		if row.AverageTokensPerS > bestSpeed {
			bestSpeed = row.AverageTokensPerS
		}
		if row.AverageLatencyMS < bestLatency {
			bestLatency = row.AverageLatencyMS
		}
	}
	for index := range rows {
		rows[index].BestPassRate = rows[index].PassRate == bestPass
		rows[index].BestTokensPerS = rows[index].AverageTokensPerS == bestSpeed
		rows[index].BestLatency = rows[index].AverageLatencyMS == bestLatency
	}
}

func sortLeaderboard(rows []ModelLeaderboardRow, sortKey string) {
	sort.SliceStable(rows, func(i, j int) bool {
		switch sortKey {
		case "model":
			return rows[i].Model < rows[j].Model
		case "latency":
			return rows[i].AverageLatencyMS < rows[j].AverageLatencyMS
		case "speed":
			return rows[i].AverageTokensPerS > rows[j].AverageTokensPerS
		default:
			if rows[i].PassRate != rows[j].PassRate {
				return rows[i].PassRate > rows[j].PassRate
			}
			return rows[i].AverageTokensPerS > rows[j].AverageTokensPerS
		}
	})
}

func compareModelTestRuns(current, baseline *ModelTestRun) []ModelTestRegression {
	currentRows := indexLeaderboard(buildModelLeaderboard(current, "model"))
	baselineRows := indexLeaderboard(buildModelLeaderboard(baseline, "model"))
	output := make([]ModelTestRegression, 0, len(currentRows))
	baselineResults := indexModelTestResults(baseline.Results)
	for model, row := range currentRows {
		base, ok := baselineRows[model]
		regression := ModelTestRegression{Model: model}
		if ok {
			regression.PassRateDelta = row.PassRate - base.PassRate
			regression.TokensPerSDelta = row.AverageTokensPerS - base.AverageTokensPerS
			regression.LatencyMSDelta = row.AverageLatencyMS - base.AverageLatencyMS
		}
		for _, result := range current.Results {
			key := result.Model + "\x00" + result.PromptName
			if result.Model == model && !result.Passed && baselineResults[key] {
				regression.NewFailures = append(regression.NewFailures, result.PromptName)
			}
		}
		output = append(output, regression)
	}
	sort.Slice(output, func(i, j int) bool { return output[i].Model < output[j].Model })
	return output
}

func indexLeaderboard(rows []ModelLeaderboardRow) map[string]ModelLeaderboardRow {
	index := make(map[string]ModelLeaderboardRow, len(rows))
	for _, row := range rows {
		index[row.Model] = row
	}
	return index
}

func indexModelTestResults(results []ModelTestResult) map[string]bool {
	index := make(map[string]bool, len(results))
	for _, result := range results {
		index[result.Model+"\x00"+result.PromptName] = result.Passed
	}
	return index
}

func writeModelTestCSV(dst io.Writer, rows []ModelLeaderboardRow) error {
	writer := csv.NewWriter(dst)
	if err := writer.Write([]string{"model", "prompts", "passed", "pass_rate", "average_latency_ms", "average_tokens_per_sec", "errors"}); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.Model,
			strconv.Itoa(row.Prompts),
			strconv.Itoa(row.Passed),
			strconv.FormatFloat(row.PassRate, 'f', 4, 64),
			strconv.FormatFloat(row.AverageLatencyMS, 'f', 2, 64),
			strconv.FormatFloat(row.AverageTokensPerS, 'f', 2, 64),
			strconv.Itoa(row.Errors),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func formatModelLeaderboardMarkdown(run *ModelTestRun) string {
	var output strings.Builder
	fmt.Fprintf(&output, "# ModelTest %s\n\n", run.ID)
	output.WriteString("| Model | Prompts | Passed | Pass rate | Avg ms | Avg tok/s | Errors |\n")
	output.WriteString("|---|---:|---:|---:|---:|---:|---:|\n")
	for _, row := range buildModelLeaderboard(run, "pass") {
		passMark := ""
		speedMark := ""
		if row.BestPassRate {
			passMark = " ★"
		}
		if row.BestTokensPerS {
			speedMark = " ★"
		}
		fmt.Fprintf(&output, "| %s | %d | %d | %.1f%%%s | %.1f | %.2f%s | %d |\n",
			escapeMarkdownTable(row.Model), row.Prompts, row.Passed, row.PassRate*100, passMark,
			row.AverageLatencyMS, row.AverageTokensPerS, speedMark, row.Errors)
	}
	return output.String()
}

func escapeMarkdownTable(value string) string {
	return strings.ReplaceAll(value, "|", "\\|")
}
