package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTelegramBenchmarkResultsAreBoundedAndOmitReplies(t *testing.T) {
	run := &ModelTestRun{ID: "mtest_example", Status: "completed"}
	for i := 0; i < tgMaxBenchmarkResults+2; i++ {
		run.Results = append(run.Results, ModelTestResult{
			Model: "hf.co/owner/model:q4", Status: 200, Passed: true, LatencyMS: 123, TokensPerSec: 4.5,
			Excerpt: "private response", Error: "private error",
		})
	}
	putModelTestRun(t, run)
	var got struct {
		Run          tgBenchmarkRun      `json:"run"`
		TotalResults int                 `json:"total_results"`
		Results      []tgBenchmarkResult `json:"results"`
	}
	reply := tgBenchmarkResults(context.Background(), run.ID)
	if err := json.Unmarshal([]byte(reply), &got); err != nil {
		t.Fatal(err)
	}
	if got.Run.ID != run.ID || got.Run.Status != "completed" || got.TotalResults != tgMaxBenchmarkResults+2 || len(got.Results) != tgMaxBenchmarkResults {
		t.Fatalf("unexpected benchmark summary: %+v", got)
	}
	if got.Results[0].Model != "hf.co/owner/model:q4" || got.Results[0].TokensPerSecond != 4.5 || strings.Contains(reply, "private") {
		t.Fatalf("unexpected result data: %s", reply)
	}
	if reply := tgBenchmarkResults(context.Background(), "missing"); !strings.Contains(reply, "not found") {
		t.Fatalf("missing run: %q", reply)
	}
}

func TestTelegramBenchmarkRunList(t *testing.T) {
	run := &ModelTestRun{ID: "mtest_list", Status: "running"}
	putModelTestRun(t, run)
	modelTestMu.Lock()
	previous := modelTestOrder
	modelTestOrder = []string{run.ID}
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		modelTestOrder = previous
		modelTestMu.Unlock()
	})
	reply := tgBenchmarkRuns()
	if !strings.Contains(reply, `"run_id":"mtest_list"`) || !strings.Contains(reply, `"status":"running"`) {
		t.Fatalf("run list = %s", reply)
	}
}

func TestTelegramBenchmarkResultsCommand(t *testing.T) {
	putModelTestRun(t, &ModelTestRun{ID: "mtest_command", Status: "running"})
	bridge, fake, client := newTGCommandBridge(t)
	bridge.handleTGMessage(context.Background(), client, &tgMessage{
		MessageID: 1, From: &tgUser{ID: tgTestChat}, Chat: tgChat{ID: tgTestChat}, Text: "/benchmark_results mtest_command",
	})
	sent, calls := fake.Take()
	if len(sent) != 1 || !strings.Contains(sent[0], `"run_id":"mtest_command"`) || len(calls) != 0 {
		t.Fatalf("sent=%q calls=%q", sent, calls)
	}
}
