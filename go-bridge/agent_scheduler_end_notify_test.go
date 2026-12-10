package main

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// sentAlerts collects the bridge alerts of one test bridge.
type sentAlerts struct {
	mu    sync.Mutex
	texts []string
}

func captureBridgeAlerts(b *Bridge) *sentAlerts {
	alerts := &sentAlerts{}
	b.bridgeAlertSink = func(name, message string) {
		alerts.mu.Lock()
		alerts.texts = append(alerts.texts, message)
		alerts.mu.Unlock()
	}
	return alerts
}

func (a *sentAlerts) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.texts...)
}

// gatedScheduledJob starts a scheduled run of an agent that needs approval
// and waits until it pauses.
func gatedScheduledJob(t *testing.T) (*Bridge, *AgentJob, *sentAlerts) {
	t.Helper()
	gated := dailyAgent("zz-sched", "08:17")
	gated.Tools = []string{"web_fetch"}
	gated.Approvals = []string{"web_fetch"}
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true, BridgeToken: "admin-token"}, gated)
	alerts := captureBridgeAlerts(bridge)
	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitAgentJobStatus(t, job, "waiting_approval")
	return bridge, job, alerts
}

func wantOneRunResult(t *testing.T, bridge *Bridge, alerts *sentAlerts, job *AgentJob, status string) {
	t.Helper()
	waitFor(t, "record says "+status, func() bool {
		runs := scheduledRunsOf(bridge, "zz-sched")
		return len(runs) == 1 && runs[0].Outcome == status
	})
	waitFor(t, "a result message", func() bool { return len(alerts.all()) > 0 })
	time.Sleep(100 * time.Millisecond) // room for a second message that must not come
	texts := alerts.all()
	if len(texts) != 1 {
		t.Fatalf("result messages = %q, want exactly one", texts)
	}
	for _, want := range []string{job.ID, tr("en", scheduledRunOutcomeKeys[status])} {
		if !strings.Contains(texts[0], want) {
			t.Errorf("result message %q does not name %q", texts[0], want)
		}
	}
}

// A scheduled run that waits for approval and is denied has no goroutine
// left to report it, so the deny itself tells the admins.
func TestDeniedScheduledRunTellsTheAdmins(t *testing.T) {
	bridge, job, alerts := gatedScheduledJob(t)
	if code := denyJob(bridge, job.ID); code != http.StatusOK {
		t.Fatalf("deny = %d", code)
	}
	wantOneRunResult(t, bridge, alerts, job, "cancelled")
}

// A scheduled run whose approval never comes expires; the monitor tick
// expires it on time and tells the admins.
func TestExpiredScheduledRunTellsTheAdmins(t *testing.T) {
	bridge, job, alerts := gatedScheduledJob(t)
	job.mu.Lock()
	job.UpdatedAt = schedAt(8, 20, 0).Add(-waitingAgentJobTTL - time.Minute).Format(time.RFC3339Nano)
	job.mu.Unlock()
	bridge.agentSchedulerTick(schedAt(8, 20, 0))
	if got := agentJobState(job); got != "expired" {
		t.Fatalf("job status %q after its approval waited too long, want expired", got)
	}
	wantOneRunResult(t, bridge, alerts, job, "expired")
}

// A running scheduled job that is cancelled is reported once, by its own
// goroutine, not a second time by the deny.
func TestCancelledRunningScheduledRunIsReportedOnce(t *testing.T) {
	bridge, device := newSchedulerTestBridge(t, Config{AgentScheduler: true, BridgeToken: "admin-token"}, dailyAgent("zz-sched", "08:17"))
	alerts := captureBridgeAlerts(bridge)
	device.release = make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(device.release) }) })
	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitFor(t, "the run calls the model", func() bool { return device.hits.Load() == 1 })
	if code := denyJob(bridge, job.ID); code != http.StatusOK {
		t.Fatalf("cancel = %d", code)
	}
	wantOneRunResult(t, bridge, alerts, job, "cancelled")
}
