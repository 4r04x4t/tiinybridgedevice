package main

import "testing"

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
