package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func jobTime(age time.Duration) string {
	return time.Now().Add(-age).UTC().Format(time.RFC3339Nano)
}

func jobStatusOf(t *testing.T, id string) string {
	t.Helper()
	job, ok := loadAgentJobCheckpoint(id)
	if !ok {
		return "(gone)"
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.Status
}

func approveJob(bridge *Bridge, id string) (int, string) {
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs/"+id+"/approve", "", "admin-token", "192.168.1.72:40000")
	return rec.Code, rec.Body.String()
}

func TestWaitingJobsAreCappedToTheNewest(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	const surplus = 5
	for i := 0; i < maxWaitingAgentJobs+surplus; i++ {
		// job_wait_00 is the oldest; all of them are well inside the 24 hours.
		writeJobFile(t, dir, fmt.Sprintf("job_wait_%02d", i), "waiting_approval", jobTime(time.Duration(60-i)*time.Minute))
	}
	pruneAgentJobs()
	for i := 0; i < maxWaitingAgentJobs+surplus; i++ {
		id := fmt.Sprintf("job_wait_%02d", i)
		want := "waiting_approval"
		if i < surplus {
			want = "expired"
		}
		if got := jobStatusOf(t, id); got != want {
			t.Fatalf("%s is %s, want %s: only the newest %d waiting jobs are kept", id, got, want, maxWaitingAgentJobs)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "job_wait_00.json"))
	if err != nil || !strings.Contains(string(raw), `"status": "expired"`) {
		t.Fatalf("the expiry was not written to the job file: %v %s", err, raw)
	}
}

func TestWaitingJobExpiresAfterADay(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	writeJobFile(t, dir, "job_stale", "waiting_approval", jobTime(waitingAgentJobTTL+time.Hour))
	writeJobFile(t, dir, "job_fresh", "waiting_approval", jobTime(waitingAgentJobTTL-time.Hour))

	// No other job activity happened: the approval itself must notice the age.
	if code, body := approveJob(bridge, "job_stale"); code != http.StatusConflict || !strings.Contains(body, "job_not_waiting") {
		t.Fatalf("a job that waited longer than a day was approved: %d %s", code, body)
	}
	if got := jobStatusOf(t, "job_stale"); got != "expired" {
		t.Fatalf("stale job is %s, want expired", got)
	}
	rec := authTestRequest(bridge, http.MethodGet, "/router/agents/jobs/job_stale", "", "admin-token", "192.168.1.72:40000")
	if !strings.Contains(rec.Body.String(), `"status":"expired"`) || !strings.Contains(rec.Body.String(), "24 hours") {
		t.Fatalf("the job does not say why it ended: %s", rec.Body.String())
	}
	if code, body := approveJob(bridge, "job_fresh"); code != http.StatusOK {
		t.Fatalf("a job inside its 24 hours could not be approved: %d %s", code, body)
	}
	agentJobsRunning.Wait()
	if got := jobStatusOf(t, "job_fresh"); got != "completed" || model.requestBodies() == "" {
		t.Fatalf("the approved job is %s", got)
	}
}

func TestExpiredJobsAreEvictedLikeFinishedJobs(t *testing.T) {
	dir := useIsolatedAgentJobs(t)
	const stale = maxFinishedAgentJobs + 10
	for i := 0; i < stale; i++ {
		writeJobFile(t, dir, fmt.Sprintf("job_old_%02d", i), "waiting_approval", jobTime(48*time.Hour))
	}
	writeJobFile(t, dir, "job_no_time", "waiting_approval", "")
	pruneAgentJobs()
	files, _ := filepath.Glob(filepath.Join(dir, "job_*.json"))
	agentJobsMu.RLock()
	inMemory := len(agentJobsMap)
	agentJobsMu.RUnlock()
	if len(files) != maxFinishedAgentJobs || inMemory != maxFinishedAgentJobs {
		t.Fatalf("%d expired jobs left %d files and %d records, want %d", stale+1, len(files), inMemory, maxFinishedAgentJobs)
	}
	for _, file := range files {
		if raw, _ := os.ReadFile(file); !strings.Contains(string(raw), `"status": "expired"`) {
			t.Fatalf("%s was kept but is not expired: %s", filepath.Base(file), raw)
		}
	}
}

// writeWaitingTriggeredJob leaves on flash what an earlier bridge process
// saved for a scheduled job that waits for approval since the given time.
func writeWaitingTriggeredJob(t *testing.T, id string, since time.Time) {
	t.Helper()
	raw := fmt.Sprintf(`{"id":%q,"agent":"ops","task":"old","status":"waiting_approval","trigger":"schedule:hourly","updated_at":%q}`, id, since.UTC().Format(time.RFC3339Nano))
	if err := os.WriteFile(agentJobFile(id), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

// A job can still be approved after a restart, but only by somebody who
// learns its random id, so the first job list after the restart shows it.
func TestWaitingJobIsListedAfterARestart(t *testing.T) {
	useIsolatedAgentJobs(t)
	writeWaitingTriggeredJob(t, "job_before_restart", time.Now().Add(-time.Hour))
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	rec := authTestRequest(bridge, http.MethodGet, "/router/agents/jobs", "", "admin-token", lanTestRemoteAddr)
	if !strings.Contains(rec.Body.String(), "job_before_restart") || !strings.Contains(rec.Body.String(), "waiting_approval") {
		t.Fatalf("the waiting job of the earlier process is not listed: %d %s", rec.Code, rec.Body.String())
	}
}

// The scheduler tick ends a wait of more than a day and tells the admins once,
// also when the wait began before the restart.
func TestTickExpiresAJobThatWaitedAcrossARestart(t *testing.T) {
	useIsolatedAgentJobs(t)
	now := schedAt(8, 20, 0)
	writeWaitingTriggeredJob(t, "job_before_restart", now.Add(-waitingAgentJobTTL-time.Hour))
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token", AgentScheduler: true})
	alerts := captureBridgeAlerts(bridge)
	bridge.agentSchedulerTick(now)
	bridge.agentSchedulerTick(now.Add(time.Minute))
	if raw, err := os.ReadFile(agentJobFile("job_before_restart")); err != nil || !strings.Contains(string(raw), `"status": "expired"`) {
		t.Fatalf("the job still waits after a scheduler tick: %v %s", err, raw)
	}
	if texts := alerts.all(); len(texts) != 1 || !strings.Contains(texts[0], "job_before_restart") {
		t.Fatalf("result messages = %q, want one that names the job", texts)
	}
}
