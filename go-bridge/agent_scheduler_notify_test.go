package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The result of a scheduled run reaches the admins' private chats only. The
// fake device of newAlertTestBridge refuses connections, so the run fails.
func TestScheduledRunResultGoesToAdminChatsOnly(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge, recorder := newAlertTestBridge(t, "7,8,9", "8")
	bridge.state.mu.Lock()
	bridge.cfg.AgentScheduler = true
	bridge.state.mu.Unlock()
	def := dailyAgent("zz-sched", "08:17")
	bridge.agents.Upsert(def)
	t.Cleanup(func() { bridge.agents.Delete(def.Name) })

	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitAgentJobStatus(t, job, "failed")

	chats := recorder.waitChats(t, 1)
	if len(chats) != 1 || chats[0] != 8 {
		t.Fatalf("result went to chats %v, want only the admin chat 8", chats)
	}
	recorder.mu.Lock()
	text := recorder.texts[0]
	recorder.mu.Unlock()
	for _, want := range []string{"zz-sched", "schedule:daily:08:17", job.ID, tr("en", "telegram.agent_run_outcome.failed")} {
		if !strings.Contains(text, want) {
			t.Errorf("result message %q does not name %q", text, want)
		}
	}
}

// Without a Telegram token the result is only recorded.
func TestScheduledRunResultWithoutTelegramIsOnlyRecorded(t *testing.T) {
	sent := make(chan string, 4)
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent <- r.URL.Path
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	t.Cleanup(telegram.Close)
	useTestTelegramAPI(t, telegram.URL)
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true, TGAllowedUsers: "8"}, dailyAgent("zz-sched", "08:17"))

	job := bridge.agentSchedulerTick(schedAt(8, 17, 0))
	if job == nil {
		t.Fatal("08:17 started nothing")
	}
	waitFor(t, "record says completed", func() bool {
		runs := scheduledRunsOf(bridge, "zz-sched")
		return len(runs) == 1 && runs[0].Outcome == "completed"
	})
	select {
	case path := <-sent:
		t.Fatalf("a Telegram call %s was made without a bot token", path)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestScheduledRunResultTextIsTranslated(t *testing.T) {
	for _, status := range []string{"completed", "incomplete", "failed", "cancelled", "expired"} {
		key := scheduledRunOutcomeKeys[status]
		if key == "" || tr("hu", key) == tr("en", key) {
			t.Errorf("outcome %q has no Hungarian text (key %q)", status, key)
		}
	}
	if tr("hu", "telegram.agent_scheduled_result") == tr("en", "telegram.agent_scheduled_result") {
		t.Error("telegram.agent_scheduled_result has no Hungarian text")
	}
}
