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
		if code := denyJob(bridge, id); code != http.StatusOK {
			t.Fatalf("deny = %d", code)
		}
		agentJobsRunning.Wait()
		if got := jobStatusOf(t, id); got != "cancelled" {
			t.Fatalf("%s was denied but ended as %s", id, got)
		}
	}
}
