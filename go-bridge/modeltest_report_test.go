package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelTestLeaderboardSortAndBest(t *testing.T) {
	run := &ModelTestRun{Results: []ModelTestResult{
		{Model: "slow", PromptName: "a", Passed: true, LatencyMS: 100, TokensPerSec: 4},
		{Model: "slow", PromptName: "b", Passed: false, LatencyMS: 120, TokensPerSec: 2},
		{Model: "fast", PromptName: "a", Passed: true, LatencyMS: 40, TokensPerSec: 10},
		{Model: "fast", PromptName: "b", Passed: true, LatencyMS: 50, TokensPerSec: 8},
	}}
	rows := buildModelLeaderboard(run, "speed")
	if len(rows) != 2 || rows[0].Model != "fast" {
		t.Fatalf("sorted rows = %#v", rows)
	}
	if !rows[0].BestPassRate || !rows[0].BestTokensPerS || !rows[0].BestLatency {
		t.Fatalf("best markers = %#v", rows[0])
	}
}

func TestModelTestCSVAndMarkdownExports(t *testing.T) {
	run := &ModelTestRun{
		ID: "run_1",
		Results: []ModelTestResult{
			{Model: "model|quoted", PromptName: "a", Passed: true, LatencyMS: 10, TokensPerSec: 5},
		},
	}
	var output bytes.Buffer
	if err := writeModelTestCSV(&output, buildModelLeaderboard(run, "model")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "average_tokens_per_sec") || !strings.Contains(output.String(), "model|quoted") {
		t.Fatalf("CSV = %q", output.String())
	}
	markdown := formatModelLeaderboardMarkdown(run)
	if !strings.Contains(markdown, `model\|quoted`) || !strings.Contains(markdown, "100.0%") {
		t.Fatalf("Markdown = %s", markdown)
	}
}

func TestModelTestRegressionReportsNewFailures(t *testing.T) {
	baseline := &ModelTestRun{Results: []ModelTestResult{
		{Model: "m1", PromptName: "a", Passed: true, LatencyMS: 100, TokensPerSec: 4},
		{Model: "m1", PromptName: "b", Passed: true, LatencyMS: 100, TokensPerSec: 4},
	}}
	current := &ModelTestRun{Results: []ModelTestResult{
		{Model: "m1", PromptName: "a", Passed: true, LatencyMS: 80, TokensPerSec: 6},
		{Model: "m1", PromptName: "b", Passed: false, LatencyMS: 120, TokensPerSec: 2},
	}}
	rows := compareModelTestRuns(current, baseline)
	if len(rows) != 1 || len(rows[0].NewFailures) != 1 || rows[0].NewFailures[0] != "b" {
		t.Fatalf("regression = %#v", rows)
	}
	if rows[0].PassRateDelta >= 0 || rows[0].LatencyMSDelta >= 1 {
		t.Fatalf("deltas = %#v", rows[0])
	}
}

func TestModelTestLeaderboardHTTPFormat(t *testing.T) {
	bridge := &Bridge{}
	modelTestMu.Lock()
	modelTestRuns["report_test"] = &ModelTestRun{
		ID:      "report_test",
		Results: []ModelTestResult{{Model: "m1", PromptName: "a", Passed: true, LatencyMS: 10, TokensPerSec: 5}},
	}
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		delete(modelTestRuns, "report_test")
		modelTestMu.Unlock()
	})
	rec := httptest.NewRecorder()
	bridge.handleRouterModelTest(rec, httptest.NewRequest(http.MethodGet, "/router/modeltest/report_test?format=leaderboard", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"leaderboard"`) {
		t.Fatalf("leaderboard = %d %s", rec.Code, rec.Body.String())
	}
}
