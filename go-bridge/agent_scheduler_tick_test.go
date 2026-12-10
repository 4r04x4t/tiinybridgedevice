package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// schedAt is a fixed UTC time on a sane clock. The built-in agents fire at
// :00 and at 03:00 / 08:00, so the tests use other minutes.
func schedAt(hour, minute, second int) time.Time {
	return time.Date(2026, 12, 10, hour, minute, second, 0, time.UTC)
}

type schedulerTestDevice struct {
	hits    atomic.Int32
	release chan struct{} // nil: answer at once
}

// newSchedulerTestBridge returns a bridge whose model calls go to a local
// fake that answers "done", with the given agents added.
func newSchedulerTestBridge(t *testing.T, cfg Config, defs ...AgentDefinition) (*Bridge, *schedulerTestDevice) {
	t.Helper()
	device := &schedulerTestDevice{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device.hits.Add(1)
		if device.release != nil {
			select {
			case <-device.release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"done"}}],"usage":{"total_tokens":4}}`))
	}))
	useIsolatedAgentJobs(t)
	t.Cleanup(srv.Close)
	cfg.DeviceIP = strings.TrimPrefix(srv.URL, "http://")
	cfg.OpenAIUpstream = srv.URL + "/v1"
	cfg.DefaultModel = "local-coder"
	bridge := newRouteTestBridge(t, cfg)
	for _, def := range defs {
		bridge.agents.Upsert(def)
	}
	t.Cleanup(func() {
		for _, def := range defs {
			bridge.agents.Delete(def.Name)
		}
	})
	return bridge, device
}

func waitAgentJobStatus(t *testing.T, j *AgentJob, want string) {
	t.Helper()
	waitFor(t, "job "+j.ID+" "+want, func() bool { return agentJobState(j) == want })
}

func scheduledRunsOf(b *Bridge, agent string) []ScheduledAgentRun {
	var out []ScheduledAgentRun
	for _, run := range b.agents.sched.snapshot() {
		if run.Agent == agent {
			out = append(out, run)
		}
	}
	return out
}

func countAgentJobs(agent string) int {
	agentJobsMu.RLock()
	defer agentJobsMu.RUnlock()
	n := 0
	for _, j := range agentJobsMap {
		if j.Agent == agent {
			n++
		}
	}
	return n
}

func dailyAgent(name, hhmm string) AgentDefinition {
	return AgentDefinition{Name: name, MaxSteps: 2, Triggers: []string{"schedule:daily:" + hhmm}}
}

func TestAgentSchedulerTickDoesNothingWhenOff(t *testing.T) {
	bridge, device := newSchedulerTestBridge(t, Config{}, dailyAgent("zz-sched", "08:17"))

	if job := bridge.agentSchedulerTick(schedAt(8, 17, 5)); job != nil {
		t.Fatalf("tick started job %s without --agent-scheduler", job.ID)
	}
	if n := countAgentJobs("zz-sched"); n != 0 || len(scheduledRunsOf(bridge, "zz-sched")) != 0 || device.hits.Load() != 0 {
		t.Fatalf("scheduler off: jobs=%d records=%v model calls=%d", n, scheduledRunsOf(bridge, "zz-sched"), device.hits.Load())
	}
}

func TestAgentSchedulerTickStartsADueDailyTrigger(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))

	if job := bridge.agentSchedulerTick(schedAt(8, 16, 50)); job != nil {
		t.Fatalf("08:16 started job for %s", job.Agent)
	}
	job := bridge.agentSchedulerTick(schedAt(8, 17, 5))
	if job == nil || job.Agent != "zz-sched" || job.Trigger != "schedule:daily:08:17" {
		t.Fatalf("08:17 tick started %#v, want the zz-sched daily run", job)
	}
	waitAgentJobStatus(t, job, "completed")
	waitFor(t, "record says completed", func() bool {
		runs := scheduledRunsOf(bridge, "zz-sched")
		return len(runs) == 1 && runs[0].JobID == job.ID && runs[0].Outcome == "completed"
	})
}

func TestAgentSchedulerTickUsesTheUTCOffset(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true, ScheduleUTCOffset: "+01:00"}, dailyAgent("zz-sched", "09:17"))

	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil || job.Agent != "zz-sched" {
		t.Fatalf("08:17 UTC with offset +01:00 did not start the 09:17 run: %#v", job)
	}
	waitAgentJobStatus(t, job, "completed")
}

func TestAgentSchedulerRunsATriggerOncePerMinute(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))

	first := bridge.agentSchedulerTick(schedAt(8, 17, 1))
	if first == nil {
		t.Fatal("first tick of 08:17 started nothing")
	}
	waitAgentJobStatus(t, first, "completed")
	for _, second := range []int{20, 40, 59} {
		if job := bridge.agentSchedulerTick(schedAt(8, 17, second)); job != nil {
			t.Fatalf("tick at 08:17:%02d started a second run %s", second, job.ID)
		}
	}
	if n := countAgentJobs("zz-sched"); n != 1 {
		t.Fatalf("jobs for zz-sched = %d, want 1", n)
	}
}

// A tick that comes late still sees the minutes it missed, a few at most.
func TestAgentSchedulerCatchesUpAShortlyMissedMinute(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))

	bridge.agentSchedulerTick(schedAt(8, 16, 30))
	job := bridge.agentSchedulerTick(schedAt(8, 19, 30))
	if job == nil || job.Agent != "zz-sched" {
		t.Fatalf("a tick at 08:19 after one at 08:16 did not run the 08:17 trigger: %#v", job)
	}
	waitAgentJobStatus(t, job, "completed")
}

func TestAgentSchedulerSkipsWhileTheClockIsNotSane(t *testing.T) {
	bridge, device := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))

	if job := bridge.agentSchedulerTick(time.Date(1970, 1, 1, 8, 17, 0, 0, time.UTC)); job != nil {
		t.Fatalf("tick on a 1970 clock started job %s", job.ID)
	}
	if len(scheduledRunsOf(bridge, "zz-sched")) != 0 || device.hits.Load() != 0 {
		t.Fatalf("clock not sane: records=%v model calls=%d", scheduledRunsOf(bridge, "zz-sched"), device.hits.Load())
	}
}

func TestAgentSchedulerWaitsWhileTheSlotIsBusy(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))
	release := holdInferenceSlot(t, bridge) // a client holds the inference slot

	done := make(chan *AgentJob, 1)
	go func() { done <- bridge.agentSchedulerTick(schedAt(8, 17, 0)) }()
	select {
	case job := <-done:
		if job != nil {
			t.Fatalf("tick started job %s while the slot was busy", job.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tick blocked on the busy inference slot")
	}
	if runs := scheduledRunsOf(bridge, "zz-sched"); len(runs) != 1 || runs[0].Outcome != "pending" {
		t.Fatalf("busy slot: records = %#v, want one pending run", runs)
	}
	if job := bridge.agentSchedulerTick(schedAt(8, 18, 0)); job != nil {
		t.Fatal("tick at 08:18 started a run while the slot was still busy")
	}

	release()
	job := bridge.agentSchedulerTick(schedAt(8, 19, 0))
	if job == nil || job.Agent != "zz-sched" {
		t.Fatalf("free slot: the pending 08:17 run did not start: %#v", job)
	}
	waitAgentJobStatus(t, job, "completed")
}

func TestAgentSchedulerDropsARunThatWaitedTooLong(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))
	holdInferenceSlot(t, bridge)

	bridge.agentSchedulerTick(schedAt(8, 17, 0))
	bridge.agentSchedulerTick(schedAt(8, 17, 0).Add(scheduledRunPendingTTL + time.Minute))

	runs := scheduledRunsOf(bridge, "zz-sched")
	if len(runs) != 1 || !strings.HasPrefix(runs[0].Outcome, "skipped") || runs[0].JobID != "" {
		t.Fatalf("records = %#v, want the 08:17 run skipped", runs)
	}
	if countAgentJobs("zz-sched") != 0 {
		t.Fatal("a run that waited past its deadline was started")
	}
}

func TestAgentSchedulerRunsOneScheduledJobAtATime(t *testing.T) {
	bridge, device := newSchedulerTestBridge(t, Config{AgentScheduler: true},
		dailyAgent("zz-sched-a", "08:17"), dailyAgent("zz-sched-b", "08:17"))
	bridge.npuSem = nil // the slot is free, so only the one-run rule holds the second run back
	finish := holdDeviceAnswers(t, device)

	first := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if first == nil || first.Agent != "zz-sched-a" {
		t.Fatalf("08:17 started %#v, want zz-sched-a", first)
	}
	waitFor(t, "first run calls the model", func() bool { return device.hits.Load() == 1 })
	if job := bridge.agentSchedulerTick(schedAt(8, 18, 0)); job != nil {
		t.Fatalf("a second scheduled run %s started while %s runs", job.Agent, first.Agent)
	}
	if countAgentJobs("zz-sched-b") != 0 {
		t.Fatal("zz-sched-b started while zz-sched-a was running")
	}

	finish()
	waitAgentJobStatus(t, first, "completed")
	waitFor(t, "zz-sched-b starts after zz-sched-a", func() bool {
		runs := scheduledRunsOf(bridge, "zz-sched-b")
		return len(runs) == 1 && runs[0].Outcome == "completed"
	})
}

// A scheduled run has admin privilege, yet a tool that needs approval still
// stops the job until an admin approves it.
func TestScheduledRunStillWaitsForApproval(t *testing.T) {
	gated := dailyAgent("zz-sched", "08:17")
	gated.Tools = []string{"web_fetch"}
	gated.Approvals = []string{"web_fetch"}
	bridge, device := newSchedulerTestBridge(t, Config{AgentScheduler: true}, gated)

	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitAgentJobStatus(t, job, "waiting_approval")
	bridge.agentSchedulerTick(schedAt(8, 18, 0))
	if got := agentJobState(job); got != "waiting_approval" || device.hits.Load() != 0 {
		t.Fatalf("job status %q, model calls %d: the gated job ran without approval", got, device.hits.Load())
	}
	waitFor(t, "record says waiting_approval", func() bool {
		runs := scheduledRunsOf(bridge, "zz-sched")
		return len(runs) == 1 && runs[0].Outcome == "waiting_approval"
	})
}

func TestScheduledRunsAreListedWithTheAgentRuns(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, dailyAgent("zz-sched", "08:17"))
	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitAgentJobStatus(t, job, "completed")

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodGet, "/router/agents/runs", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"scheduled":[`) || !strings.Contains(body, job.ID) {
		t.Fatalf("GET /router/agents/runs = %d %s", rec.Code, body)
	}
}

func TestScheduledRunRecordsAreBounded(t *testing.T) {
	var s agentScheduler
	now := schedAt(8, 0, 0)
	for i := 0; i < maxScheduledRunRecords+10; i++ {
		s.mu.Lock()
		s.recordLocked(ScheduledAgentRun{Agent: "zz", Trigger: "schedule:hourly", Outcome: "completed"}, now)
		s.mu.Unlock()
	}
	if got := len(s.snapshot()); got != maxScheduledRunRecords {
		t.Fatalf("records = %d, want the cap %d", got, maxScheduledRunRecords)
	}

	for i := 0; i < maxPendingScheduledRuns+5; i++ {
		s.enqueue(scheduledRunRequest{agent: "zz-" + string(rune('a'+i)), trigger: "schedule:hourly"}, now)
	}
	s.mu.Lock()
	pending := len(s.pending)
	s.mu.Unlock()
	if pending != maxPendingScheduledRuns {
		t.Fatalf("pending runs = %d, want the cap %d", pending, maxPendingScheduledRuns)
	}
	skipped := 0
	for _, run := range s.snapshot() {
		if strings.HasPrefix(run.Outcome, "skipped") {
			skipped++
		}
	}
	if skipped != 5 {
		t.Fatalf("runs over the queue cap recorded as skipped = %d, want 5", skipped)
	}
}

// holdInferenceSlot takes the inference slot like a busy client. The
// returned function gives it back; the test cleanup gives it back too, so a
// test that fails early never leaves a job waiting for the slot.
func holdInferenceSlot(t *testing.T, b *Bridge) (release func()) {
	t.Helper()
	b.npuSem <- struct{}{}
	var once sync.Once
	release = func() { once.Do(func() { <-b.npuSem }) }
	t.Cleanup(release)
	return release
}

// holdDeviceAnswers makes the fake device hold every answer until the
// returned function is called; the test cleanup calls it too, so a test that
// fails early never leaves a model call hanging.
func holdDeviceAnswers(t *testing.T, device *schedulerTestDevice) (finish func()) {
	t.Helper()
	device.release = make(chan struct{})
	var once sync.Once
	finish = func() { once.Do(func() { close(device.release) }) }
	t.Cleanup(finish)
	return finish
}
