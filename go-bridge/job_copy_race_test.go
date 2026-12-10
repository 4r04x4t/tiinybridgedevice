package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// These tests poll the job routes while the job goroutine is still writing
// the job. Most of their value is under "go test -race", where a handler
// that reads a live job outside its lock is reported; without the race
// detector they still check that every reply is one consistent copy.

const jobRaceLAN = "192.168.1.70:40000"

// pollUntil calls poll every few milliseconds until it returns true.
func pollUntil(t *testing.T, what string, poll func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if poll() {
			return
		}
	}
	t.Fatalf("%s did not finish", what)
}

func getJSON(t *testing.T, bridge *Bridge, path string, into any) {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodGet, path, "", "", jobRaceLAN)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}
	if into == nil {
		return
	}
	if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
		t.Fatalf("GET %s: %v in %s", path, err, rec.Body.String())
	}
}

// newSlowChatBridge answers every chat call after the given pause, so a job
// with several calls is still running while the test polls it.
func newSlowChatBridge(t *testing.T, cfg Config, pause time.Duration) *Bridge {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(pause)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(upstream.Close)
	cfg.OpenAIUpstream = upstream.URL + "/v1"
	cfg.DefaultModel = "m"
	return newRouteTestBridge(t, cfg)
}

func TestBatchRepliesAreCopiesWhileTheBatchRuns(t *testing.T) {
	bridge := newSlowChatBridge(t, Config{}, 0)
	const items = 50
	body := strings.Repeat(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`+"\n", items)
	created := authTestRequest(bridge, http.MethodPost, "/v1/batch", body, "", jobRaceLAN)
	var accepted BatchJob
	if err := json.Unmarshal(created.Body.Bytes(), &accepted); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("create batch = %d %s", created.Code, created.Body.String())
	}
	if accepted.Status != "running" || accepted.Total != items || accepted.Completed != 0 || len(accepted.Results) != 0 {
		t.Fatalf("the 202 reply is not the job as it was accepted: %+v", accepted)
	}
	var polled BatchJob
	pollUntil(t, "batch", func() bool {
		getJSON(t, bridge, "/v1/batch/"+accepted.ID, &polled)
		if len(polled.Results) != polled.Completed {
			t.Fatalf("a polled batch is not one consistent copy: completed=%d results=%d", polled.Completed, len(polled.Results))
		}
		return polled.Status == "completed"
	})
	if polled.Completed != items {
		t.Fatalf("completed = %d, want %d", polled.Completed, items)
	}
}

func TestResearchRepliesAreCopiesWhileTheJobRuns(t *testing.T) {
	bridge := newSlowChatBridge(t, Config{OfflineMode: true}, 3*time.Millisecond)
	created := authTestRequest(bridge, http.MethodPost, "/router/research", `{"query":"what is a QR code"}`, "", jobRaceLAN)
	var accepted ResearchJob
	if err := json.Unmarshal(created.Body.Bytes(), &accepted); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("create research job = %d %s", created.Code, created.Body.String())
	}
	if accepted.Status != "running" || accepted.Report != "" || accepted.FinishedAt != "" {
		t.Fatalf("the 202 reply is not the job as it was accepted: %+v", accepted)
	}
	var one ResearchJob
	pollUntil(t, "research job", func() bool {
		var list struct {
			Jobs []ResearchJob `json:"jobs"`
		}
		getJSON(t, bridge, "/router/research", &list)
		getJSON(t, bridge, "/router/research/"+accepted.ID, &one)
		return one.Status != "running"
	})
	if one.Status != "completed" || one.Report != "OK" {
		t.Fatalf("research job = %+v", one)
	}
}

func TestModelTestRepliesAreCopiesWhileTheRunExecutes(t *testing.T) {
	bridge := newSlowChatBridge(t, Config{}, time.Millisecond)
	created := authTestRequest(bridge, http.MethodPost, "/router/modeltest", `{"models":["hf.co/a/one","hf.co/a/two","hf.co/a/three"],"suite":"coding-agent"}`, "", jobRaceLAN)
	var accepted struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &accepted); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("start modeltest = %d %s", created.Code, created.Body.String())
	}
	var run ModelTestRun
	pollUntil(t, "modeltest run", func() bool {
		getJSON(t, bridge, "/router/modeltest", nil)
		for _, format := range []string{"markdown", "csv", "leaderboard"} {
			getJSON(t, bridge, "/router/modeltest/"+accepted.RunID+"?format="+format, nil)
		}
		getJSON(t, bridge, "/router/modeltest/"+accepted.RunID, &run)
		return run.Status != "running"
	})
	if run.Status != "completed" || len(run.Results) != 6 {
		t.Fatalf("modeltest run: status=%s results=%d", run.Status, len(run.Results))
	}
}

func TestAgentJobRepliesAreCopiesWhileTheJobRuns(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge, _ := newScriptedAgentBridge(t, Config{},
		toolCallReply("tiiny_stats", `{}`), toolCallReply("tiiny_stats", `{}`), contentReply("done"))
	bridge.agents.Upsert(AgentDefinition{Name: "poller", Model: "m", Tools: []string{"tiiny_stats"}, MaxSteps: 4})
	created := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs", `{"agent":"poller","task":"report"}`, "", jobRaceLAN)
	var accepted AgentJob
	if err := json.Unmarshal(created.Body.Bytes(), &accepted); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("create job = %d %s", created.Code, created.Body.String())
	}
	var one AgentJob
	pollUntil(t, "agent job", func() bool {
		getJSON(t, bridge, "/router/agents/jobs", nil)
		getJSON(t, bridge, "/router/agents/jobs/"+accepted.ID, &one)
		_ = callMCPTool(t, bridge, "", "job_status", map[string]any{"job_id": accepted.ID})
		return finishedAgentJobStatus[one.Status]
	})
	if one.Status != "completed" || one.Result != "done" || len(one.Steps) != 3 {
		t.Fatalf("job = %s %q with %d steps", one.Status, one.Result, len(one.Steps))
	}
}
