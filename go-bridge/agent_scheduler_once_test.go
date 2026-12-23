package main

import (
	"testing"
	"time"
)

// Two paths reporting the same end of a scheduled run (for example the job's
// late pause report and the expiry) must send the result message once.
func TestScheduledRunEndIsReportedOnceWhenTwoPathsSeeIt(t *testing.T) {
	bridge, job, alerts := gatedScheduledJob(t)
	job.mu.Lock()
	job.Status = "expired"
	job.mu.Unlock()
	bridge.noteScheduledJobState(job)
	bridge.noteScheduledJobState(job)
	waitFor(t, "a result message", func() bool { return len(alerts.all()) > 0 })
	if got := alerts.all(); len(got) != 1 {
		t.Fatalf("result messages = %q, want exactly one", got)
	}
}

// The job's goroutine reports the pause for an approval just after it. When
// the run ends in between, the late report must not reopen the record: the run
// would look unfinished, and its end would be sent a second time.
func TestLatePauseReportDoesNotReopenAnEndedScheduledRun(t *testing.T) {
	bridge, job, alerts := gatedScheduledJob(t)
	agentJobsRunning.Wait() // the real report of the pause is recorded
	sched := &bridge.agents.sched

	sched.mu.Lock() // holds the late report back until the run has ended
	reported := make(chan struct{})
	go func() {
		defer close(reported)
		bridge.noteScheduledJobState(job)
	}()
	time.Sleep(20 * time.Millisecond) // the report waits for the lock
	job.expire("expired: not approved")
	status := agentJobState(job)
	previous := sched.setOutcomeLocked(0, job.ID, status)
	sched.mu.Unlock()
	<-reported

	if previous != "waiting_approval" || status != "expired" {
		t.Fatalf("the run went from %q to %q, want waiting_approval to expired", previous, status)
	}
	if runs := scheduledRunsOf(bridge, "zz-sched"); len(runs) != 1 || runs[0].Outcome != "expired" {
		t.Fatalf("runs = %+v, want one that stays expired", runs)
	}
	bridge.noteScheduledJobState(job) // the expiry's own report finds its record
	if got := alerts.all(); len(got) != 0 {
		t.Fatalf("result messages = %q, want none for an end that is already recorded", got)
	}
}
