package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
)

const tgMaxBenchmarkResults = 20

type tgBenchmarkRun struct {
	ID     string `json:"run_id"`
	Status string `json:"status"`
}

type tgBenchmarkResult struct {
	Model           string  `json:"model"`
	Passed          bool    `json:"passed"`
	HTTPStatus      int     `json:"http_status"`
	LatencyMS       int64   `json:"latency_ms"`
	TokensPerSecond float64 `json:"tokens_per_sec"`
}

func tgBenchmarkRuns() string {
	runs := make([]tgBenchmarkRun, 0, 10)
	modelTestMu.Lock()
	for _, id := range modelTestOrder {
		if run := modelTestRuns[id]; run != nil {
			runs = append(runs, tgBenchmarkRun{ID: run.ID, Status: run.Status})
		}
	}
	modelTestMu.Unlock()
	raw, _ := json.Marshal(map[string]any{"runs": runs})
	return string(raw)
}

func tgBenchmarkResults(ctx context.Context, id string) string {
	modelTestMu.Lock()
	run := modelTestRuns[id]
	if run == nil {
		modelTestMu.Unlock()
		return trCtx(ctx, "telegram.benchmark_not_found")
	}
	runInfo := tgBenchmarkRun{ID: run.ID, Status: run.Status}
	total := len(run.Results)
	results := make([]tgBenchmarkResult, 0, min(total, tgMaxBenchmarkResults))
	for _, result := range run.Results[max(0, total-tgMaxBenchmarkResults):] {
		model := ""
		if len(result.Model) <= 128 && tgHFStatusValue(strings.ReplaceAll(result.Model, ":", "/")) != "" {
			model = result.Model
		}
		speed := result.TokensPerSec
		if math.IsNaN(speed) || math.IsInf(speed, 0) {
			speed = 0
		}
		results = append(results, tgBenchmarkResult{model, result.Passed, result.Status, result.LatencyMS, speed})
	}
	modelTestMu.Unlock()
	raw, _ := json.Marshal(map[string]any{"run": runInfo, "total_results": total, "results": results})
	return string(raw)
}

func tgValidBenchmarkID(id string) bool {
	if !strings.HasPrefix(id, "mtest_") || len(id) != len("mtest_")+24 {
		return false
	}
	for _, c := range id[len("mtest_"):] {
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (b *Bridge) tgBenchmarkAction(ctx context.Context, text string) string {
	command := tgCommandWord(text)
	id := strings.TrimSpace(strings.TrimPrefix(text, command))
	if !tgValidBenchmarkID(id) {
		return tgUsageFor(ctx, command)
	}
	path := "/router/modeltest/" + id
	method := http.MethodDelete
	if command == "/benchmark_rerun" {
		path += "/rerun"
		method = http.MethodPost
	}
	return b.tgLocalJSON(ctx, method, path, nil)
}
