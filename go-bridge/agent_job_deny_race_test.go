package main

import (
	"net/http"
	"testing"
)

func denyJob(bridge *Bridge, id string) int {
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs/"+id+"/deny", "", "admin-token", "192.168.1.72:40000")
	return rec.Code
}

// A deny that lands after the approval but before the job goroutine starts
// must win: the goroutine finds the job cancelled and does no work.
func TestDenyBetweenApproveAndStartStopsTheJob(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	writeJobFile(t, dir, "job_race", "waiting_approval", jobTime(0))
	job, ok := loadAgentJobCheckpoint("job_race")
	if !ok {
		t.Fatal("job file not loaded")
	}
	job.mu.Lock()
	job.Status = "resuming" // what the approve route leaves before its goroutine runs
	job.mu.Unlock()
	if code := denyJob(bridge, job.ID); code != http.StatusOK {
		t.Fatalf("deny = %d", code)
	}
	bridge.executeDurableAgentJob(job, true) // the goroutine of the approval, arriving late
	if got := jobStatusOf(t, job.ID); got != "cancelled" {
		t.Fatalf("a denied job ended as %s, want cancelled", got)
	}
	if body := model.requestBodies(); body != "" {
		t.Fatalf("a denied job still called the model: %s", body)
	}
}

// The same holds for a new job that is cancelled before its goroutine starts.
func TestCancelBeforeStartStopsANewJob(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	job := &AgentJob{ID: "job_new_race", Agent: "web", Task: "t", Status: "queued"}
	agentJobsMu.Lock()
	agentJobsMap[job.ID] = job
	agentJobsMu.Unlock()
	if code := denyJob(bridge, job.ID); code != http.StatusOK {
		t.Fatalf("cancel = %d", code)
	}
	bridge.executeDurableAgentJob(job, false)
	if got := jobStatusOf(t, job.ID); got != "cancelled" {
		t.Fatalf("a cancelled job ended as %s, want cancelled", got)
	}
	if body := model.requestBodies(); body != "" {
		t.Fatalf("a cancelled job still called the model: %s", body)
	}
}

// Approve and deny racing through the routes: whatever the order, a denied
// job stays cancelled. The race detector run (VERIFY_RACE=1) checks the locking.
func TestApproveAndDenyRaceEndsCancelled(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	for i := 0; i < 20; i++ {
		id := "job_race_" + string(rune('a'+i))
		writeJobFile(t, dir, id, "waiting_approval", jobTime(0))
		if code, body := approveJob(bridge, id); code != http.StatusOK {
			t.Fatalf("approve = %d %s", code, body)
		}
		code := denyJob(bridge, id)
		agentJobsRunning.Wait()
		got := jobStatusOf(t, id)
		switch {
		case code == http.StatusOK && got != "cancelled":
			t.Fatalf("%s was denied but ended as %s", id, got)
		case code == http.StatusConflict && !finishedAgentJobStatus[got]:
			t.Fatalf("deny of %s answered 409 although the job is %s", id, got)
		case code != http.StatusOK && code != http.StatusConflict:
			t.Fatalf("deny = %d", code)
		}
	}
}

// A deny that arrives after the job finished must not rewrite its result.
func TestDenyOfAFinishedJobKeepsItsResult(t *testing.T) {
	for _, status := range []string{"completed", "failed", "expired"} {
		dir := useIsolatedAgentJobs(t)
		bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
		id := "job_done_" + status
		writeJobFile(t, dir, id, status, jobTime(0))
		if _, ok := loadAgentJobCheckpoint(id); !ok {
			t.Fatalf("%s: job file not loaded", status)
		}
		if code := denyJob(bridge, id); code != http.StatusConflict {
			t.Fatalf("%s: deny = %d, want 409", status, code)
		}
		if got := jobStatusOf(t, id); got != status {
			t.Fatalf("a deny rewrote a %s job as %s", status, got)
		}
	}
}
