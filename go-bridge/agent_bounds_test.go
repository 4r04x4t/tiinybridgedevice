package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// recordSlack is the room a truncation marker may take on top of a cap.
const recordSlack = 32

func manyToolCallsReply(count int) string {
	calls := make([]map[string]any, 0, count)
	for i := 0; i < count; i++ {
		calls = append(calls, map[string]any{
			"id": fmt.Sprintf("call_%d", i), "type": "function",
			"function": map[string]any{"name": "tiiny_stats", "arguments": "{}"},
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": "", "tool_calls": calls}}},
		"usage":   map[string]any{"total_tokens": 1},
	})
	return string(raw)
}

func contentReply(content string) string {
	raw, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": content}}},
		"usage":   map[string]any{"total_tokens": 1},
	})
	return string(raw)
}

func TestAgentTraceRecordsAreBounded(t *testing.T) {
	longAnswer := strings.Repeat("answer ", 20000)
	bridge, _ := newScriptedAgentBridge(t, Config{},
		manyToolCallsReply(maxAgentToolCallsPerStep+3), contentReply(longAnswer))
	bridge.agents.Upsert(AgentDefinition{Name: "bounded", Model: "m", Tools: []string{"tiiny_stats"}, MaxSteps: 3})
	trace, _ := bridge.runAgentLoop(context.Background(), "bounded", strings.Repeat("task ", 200000), "", "", nil)
	if trace.Result != longAnswer {
		t.Fatalf("the caller did not get the whole answer: %d bytes", len(trace.Result))
	}
	stored, ok := bridge.agents.GetTrace(trace.ID)
	if !ok {
		t.Fatal("trace was not recorded")
	}
	if len(stored.Task) > maxAgentTaskRecordBytes+recordSlack {
		t.Fatalf("recorded task = %d bytes, cap %d", len(stored.Task), maxAgentTaskRecordBytes)
	}
	if len(stored.Result) > maxAgentResultRecordBytes+recordSlack {
		t.Fatalf("recorded result = %d bytes, cap %d", len(stored.Result), maxAgentResultRecordBytes)
	}
	toolSteps := 0
	for _, step := range stored.Steps {
		if step.Kind == "tool" {
			toolSteps++
		}
		if len(step.Output) > maxAgentStepRecordBytes+recordSlack {
			t.Fatalf("recorded %s step output = %d bytes, cap %d", step.Kind, len(step.Output), maxAgentStepRecordBytes)
		}
	}
	if toolSteps != maxAgentToolCallsPerStep {
		t.Fatalf("tool calls run from one model reply = %d, cap %d", toolSteps, maxAgentToolCallsPerStep)
	}
}

func TestAgentTraceCutsUpstreamErrorBodies(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("stack frame ", 100000)))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", DefaultModel: "m"})
	trace, _ := bridge.runAgentLoop(context.Background(), "web", "hello", "", "", nil)
	if trace.Status != "failed" || !strings.Contains(trace.Error, "HTTP 500") {
		t.Fatalf("trace = %s %q", trace.Status, trace.Error)
	}
	if len(trace.Error) > maxAgentErrorBytes+recordSlack {
		t.Fatalf("recorded error = %d bytes, cap %d", len(trace.Error), maxAgentErrorBytes)
	}
}

func useIsolatedAgentJobs(t *testing.T) string {
	t.Helper()
	previousDir := agentJobsDir
	agentJobsDir = t.TempDir()
	agentJobsMu.Lock()
	previousMap := agentJobsMap
	agentJobsMap = make(map[string]*AgentJob)
	agentJobsMu.Unlock()
	t.Cleanup(func() {
		agentJobsRunning.Wait() // no job goroutine may still use the store
		agentJobsMu.Lock()
		agentJobsMap = previousMap
		agentJobsMu.Unlock()
		agentJobsDir = previousDir
	})
	return agentJobsDir
}

func writeJobFile(t *testing.T, dir, id, status, updatedAt string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": id, "agent": "web", "task": "old", "status": status, "updated_at": updatedAt})
	if err := os.WriteFile(filepath.Join(dir, id+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func waitForJobEnd(t *testing.T, job *AgentJob) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job.mu.Lock()
		status := job.Status
		job.mu.Unlock()
		if status == "completed" || status == "failed" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", job.ID)
}

func TestFinishedAgentJobsAreEvictedWithTheirFiles(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	// Left over from an earlier bridge process: finished jobs must count
	// towards the limit, a job that still waits for approval must survive
	// (while it is inside its 24 hours: see agent_waiting_jobs_test.go).
	writeJobFile(t, dir, "job_leftover_done", "completed", "2020-01-01T00:00:00Z")
	writeJobFile(t, dir, "job_leftover_waiting", "waiting_approval", time.Now().UTC().Format(time.RFC3339))
	bridge, _ := newScriptedAgentBridge(t, Config{})
	bridge.agents.Upsert(AgentDefinition{Name: "quick", Model: "m", Tools: []string{"tiiny_stats"}, MaxSteps: 1})
	var first *AgentJob
	for i := 0; i < maxFinishedAgentJobs+3; i++ {
		job := bridge.startDurableAgentJob(context.Background(), "quick", "run", "")
		if first == nil {
			first = job
		}
		waitForJobEnd(t, job)
	}
	bridge.startDurableAgentJob(context.Background(), "quick", "run", "") // pruning also runs when a job is created
	files, _ := filepath.Glob(filepath.Join(dir, "job_*.json"))
	if limit := maxFinishedAgentJobs + 2; len(files) > limit { // + the waiting job and the newest job
		t.Fatalf("job files on disk = %d, want at most %d", len(files), limit)
	}
	agentJobsMu.RLock()
	inMemory := len(agentJobsMap)
	agentJobsMu.RUnlock()
	if limit := maxFinishedAgentJobs + 2; inMemory > limit {
		t.Fatalf("jobs in memory = %d, want at most %d", inMemory, limit)
	}
	for _, evicted := range []string{"job_leftover_done", first.ID} {
		if _, err := os.Stat(filepath.Join(dir, evicted+".json")); !os.IsNotExist(err) {
			t.Fatalf("the oldest finished job %s still has its file", evicted)
		}
		if _, ok := loadAgentJobCheckpoint(evicted); ok {
			t.Fatalf("the oldest finished job %s is still readable", evicted)
		}
	}
	if _, ok := loadAgentJobCheckpoint("job_leftover_waiting"); !ok {
		t.Fatal("a job that waits for approval was evicted")
	}
}

func TestDurableJobRecordsAreBounded(t *testing.T) {
	useIsolatedAgentJobs(t)
	longAnswer := strings.Repeat("answer ", 20000)
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"}, contentReply(longAnswer))
	bridge.agents.Upsert(AgentDefinition{Name: "quick", Model: "m", Tools: []string{"tiiny_stats"}, MaxSteps: 1})
	job := bridge.startDurableAgentJob(context.Background(), "quick", strings.Repeat("task ", 20000), "")
	waitForJobEnd(t, job)
	job.mu.Lock()
	taskBytes, resultBytes := len(job.Task), len(job.Result)
	job.mu.Unlock()
	if taskBytes > maxAgentTaskRecordBytes+recordSlack || resultBytes > maxAgentResultRecordBytes+recordSlack {
		t.Fatalf("job record keeps task %d and result %d bytes", taskBytes, resultBytes)
	}
	body, _ := json.Marshal(map[string]any{"agent": "quick", "task": strings.Repeat("task ", 5000)})
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs", string(body), "admin-token", "192.168.1.91:40000")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "task_too_long") {
		t.Fatalf("an oversized job task was accepted: %d %.200s", rec.Code, rec.Body.String())
	}
}

func TestLocalToolInlineInputsAreBounded(t *testing.T) {
	var prompts []string
	chat := func(_ context.Context, _, _, prompt string, _ int) (string, error) {
		prompts = append(prompts, prompt)
		return "ok", nil
	}
	huge := strings.Repeat("log line\n", 200000) + "FAIL: TestLast"
	result := executeLocalMCPTool(context.Background(), "", "local_llm", map[string]any{"prompt": huge}, chat, nil)
	if result["isError"] != true || len(prompts) != 0 {
		t.Fatalf("an oversized local_llm prompt reached the model: %v", result["isError"])
	}
	result = executeLocalMCPTool(context.Background(), "", "local_log_digest", map[string]any{"command_output": huge}, chat, nil)
	if result["isError"] == true || len(prompts) != 1 {
		t.Fatalf("local_log_digest refused a long log instead of cutting it: %v", result)
	}
	if len(prompts[0]) > maxLocalInlineInputBytes+128 || !strings.HasSuffix(prompts[0], "FAIL: TestLast") {
		t.Fatalf("log digest input = %d bytes, want the last %d bytes of the log", len(prompts[0]), maxLocalInlineInputBytes)
	}
}
