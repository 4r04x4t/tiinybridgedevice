package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// maxScheduleUTCOffset is the largest offset in use anywhere (UTC+14).
const maxScheduleUTCOffset = 14 * time.Hour

// parseScheduleUTCOffset reads --schedule-utc-offset ("+01:00", "-05:30").
// The router ships no time zone data, so schedule times use a fixed offset;
// an empty value means UTC.
func parseScheduleUTCOffset(raw string) (*time.Location, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.UTC, nil
	}
	bad := fmt.Errorf("invalid --schedule-utc-offset %q: use +HH:MM or -HH:MM, e.g. +01:00 or -05:30", raw)
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return nil, bad
	}
	for _, i := range []int{1, 2, 4, 5} {
		if s[i] < '0' || s[i] > '9' {
			return nil, bad
		}
	}
	hours := int(s[1]-'0')*10 + int(s[2]-'0')
	minutes := int(s[4]-'0')*10 + int(s[5]-'0')
	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if minutes > 59 || offset > maxScheduleUTCOffset {
		return nil, bad
	}
	if s[0] == '-' {
		offset = -offset
	}
	return time.FixedZone("UTC"+s, int(offset/time.Second)), nil
}

// agentSchedulerEnabled reports --agent-scheduler. POST /router/settings
// (agent_scheduler) can switch it at run time, so it is read under the state
// lock.
func (b *Bridge) agentSchedulerEnabled() bool {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return b.cfg.AgentScheduler
}

// The scheduler keeps little state, all of it bounded: the last minute it
// looked at, a short queue of runs that wait for the inference slot, and a
// record of the recent scheduled and event runs.
const (
	maxScheduledRunRecords    = 32
	maxPendingScheduledRuns   = 8
	scheduledRunPendingTTL    = 30 * time.Minute
	maxScheduleCatchUpMinutes = 10
	maxScheduledDetailBytes   = 200
)

// ScheduledAgentRun is one entry of the record of recent scheduled and event
// runs. Outcome is "pending", "started", the job status after that, or
// "skipped: <reason>".
type ScheduledAgentRun struct {
	At      string `json:"at"`
	Trigger string `json:"trigger"`
	Agent   string `json:"agent"`
	Detail  string `json:"detail,omitempty"`
	JobID   string `json:"job_id,omitempty"`
	Outcome string `json:"outcome"`
	seq     uint64
	// incident names the event occurrence, so the same incident starts an
	// event trigger only once.
	incident string
}

type scheduledRunRequest struct {
	agent, trigger, task, detail, incident string
	queuedAt                               time.Time
	seq                                    uint64
}

// agentScheduler is the per-bridge state of the schedule and event triggers.
// Its zero value is ready to use.
type agentScheduler struct {
	mu         sync.Mutex
	lastMinute int64 // last Unix minute the triggers were checked for; 0 = none
	pending    []scheduledRunRequest
	active     *AgentJob // the scheduled run that may still use the slot
	runs       []ScheduledAgentRun
	nextSeq    uint64
}

func clockSaneAt(now time.Time) bool {
	return now.Year() >= 2025
}

// agentSchedulerTick checks the schedule triggers once per minute and starts
// at most one waiting run. The monitor loop calls it on every pass with
// time.Now(); the tests pass a fixed clock. It never waits for the inference
// slot.
func (b *Bridge) agentSchedulerTick(now time.Time) *AgentJob {
	if b.agents == nil {
		return nil
	}
	s := &b.agents.sched
	b.state.mu.RLock()
	enabled, offset := b.cfg.AgentScheduler, b.cfg.ScheduleUTCOffset
	b.state.mu.RUnlock()
	if !enabled || !clockSaneAt(now) {
		s.forget()
		return nil
	}
	loc, err := parseScheduleUTCOffset(offset)
	if err != nil {
		return nil // newBridge refuses a bad offset; this is only a guard
	}
	// A waiting scheduled run blocks its trigger, so the tick expires the
	// waiting jobs on time instead of when somebody next opens the job list.
	b.endOverdueAgentJobs(now)
	for _, minute := range s.dueMinutes(now) {
		b.enqueueDueSchedules(minute.In(loc), now)
	}
	s.mu.Lock()
	s.expirePendingLocked(now)
	s.mu.Unlock()
	return b.dispatchScheduledRun()
}

// dueMinutes returns the minutes not yet checked, up to now. A tick that
// comes a few minutes late still checks the minutes it missed; after a longer
// gap or a clock step back by more than an hour only the current minute
// counts.
func (s *agentScheduler) dueMinutes(now time.Time) []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := now.Unix() / 60
	first := s.lastMinute + 1
	if current-s.lastMinute > maxScheduleCatchUpMinutes || current < s.lastMinute-60 {
		first = current
	}
	if first > current {
		return nil
	}
	s.lastMinute = current
	minutes := make([]time.Time, 0, int(current-first+1))
	for m := first; m <= current; m++ {
		minutes = append(minutes, time.Unix(m*60, 0))
	}
	return minutes
}

// forget drops the waiting runs when the scheduler is switched off or the
// clock is not sane, so neither old runs nor old minutes fire later.
func (s *agentScheduler) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastMinute = 0
	for _, req := range s.pending {
		s.setOutcomeLocked(req.seq, "", "skipped: scheduler off or clock not set")
	}
	s.pending = s.pending[:0]
}

// scheduleTriggerDue reports whether a schedule trigger fires in the local
// minute: "schedule:hourly" at minute 0, "schedule:daily:HH:MM" at HH:MM.
func scheduleTriggerDue(trigger string, local time.Time) bool {
	switch {
	case trigger == "schedule:hourly":
		return local.Minute() == 0
	case strings.HasPrefix(trigger, "schedule:daily:"):
		return strings.TrimPrefix(trigger, "schedule:daily:") == local.Format("15:04")
	}
	return false
}

func (b *Bridge) enqueueDueSchedules(local, now time.Time) {
	for _, def := range b.agents.List() {
		for _, raw := range def.Triggers {
			trigger := strings.ToLower(strings.TrimSpace(raw))
			if !scheduleTriggerDue(trigger, local) {
				continue
			}
			b.agents.sched.enqueue(scheduledRunRequest{
				agent:   def.Name,
				trigger: trigger,
				task:    "Scheduled run (" + trigger + ")",
			}, now)
		}
	}
}

// enqueue adds a run to the waiting queue unless the same trigger already
// waits, the same incident already ran, or the trigger's previous run is not
// finished yet.
func (s *agentScheduler) enqueue(req scheduledRunRequest, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.duplicateLocked(req) {
		return
	}
	req.queuedAt = now
	record := ScheduledAgentRun{Trigger: req.trigger, Agent: req.agent, Detail: req.detail, Outcome: "pending", incident: req.incident}
	switch {
	case s.previousRunOpenLocked(req):
		record.Outcome = "skipped: the previous run of this trigger is not finished"
		s.recordLocked(record, now)
	case len(s.pending) >= maxPendingScheduledRuns:
		record.Outcome = "skipped: too many runs waiting"
		s.recordLocked(record, now)
	default:
		req.seq = s.recordLocked(record, now)
		s.pending = append(s.pending, req)
	}
}

func (s *agentScheduler) duplicateLocked(req scheduledRunRequest) bool {
	for _, p := range s.pending {
		if p.agent == req.agent && p.trigger == req.trigger {
			return true
		}
	}
	if req.incident == "" {
		return false
	}
	for _, run := range s.runs {
		if run.Agent == req.agent && run.Trigger == req.trigger && run.incident == req.incident {
			return true
		}
	}
	return false
}

// previousRunOpenLocked reports whether the newest run of the same trigger
// has a job that is still queued, running or waiting for approval, so an
// unanswered approval does not pile up a new job every hour.
func (s *agentScheduler) previousRunOpenLocked(req scheduledRunRequest) bool {
	for i := len(s.runs) - 1; i >= 0; i-- {
		run := s.runs[i]
		if run.Agent != req.agent || run.Trigger != req.trigger || run.JobID == "" {
			continue
		}
		status := agentJobStatusByID(run.JobID)
		return status != "" && !finishedAgentJobStatus[status]
	}
	return false
}

func agentJobStatusByID(id string) string {
	agentJobsMu.RLock()
	j := agentJobsMap[id]
	agentJobsMu.RUnlock()
	if j == nil {
		return ""
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Status
}

// recordLocked appends a run to the bounded record and returns its number.
func (s *agentScheduler) recordLocked(run ScheduledAgentRun, now time.Time) uint64 {
	s.nextSeq++
	run.seq = s.nextSeq
	run.At = now.UTC().Format(time.RFC3339)
	run.Detail = truncateForRecord(run.Detail, maxScheduledDetailBytes)
	if len(s.runs) >= maxScheduledRunRecords {
		copy(s.runs, s.runs[1:])
		s.runs = s.runs[:len(s.runs)-1]
	}
	s.runs = append(s.runs, run)
	return run.seq
}

// setOutcomeLocked updates a record found by its number, or by its job ID
// when seq is 0. A record that already left the ring is not touched.
func (s *agentScheduler) setOutcomeLocked(seq uint64, jobID, outcome string) (previous string) {
	for i := range s.runs {
		run := &s.runs[i]
		if (seq != 0 && run.seq == seq) || (seq == 0 && jobID != "" && run.JobID == jobID) {
			if jobID != "" {
				run.JobID = jobID
			}
			previous = run.Outcome
			run.Outcome = outcome
			return previous
		}
	}
	return ""
}

func (s *agentScheduler) snapshot() []ScheduledAgentRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(make([]ScheduledAgentRun, 0, len(s.runs)), s.runs...)
}

// activeLocked reports whether the last scheduled run may still use the
// inference slot. A run that waits for approval does not.
func (s *agentScheduler) activeLocked() bool {
	if s.active == nil {
		return false
	}
	switch agentJobState(s.active) {
	case "queued", "running", "resuming":
		return true
	}
	s.active = nil
	return false
}

func agentJobState(j *AgentJob) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Status
}

// inferenceSlotBusy looks at the slot without taking it.
func (b *Bridge) inferenceSlotBusy() bool {
	return b.npuSem != nil && len(b.npuSem) >= cap(b.npuSem)
}

// dispatchScheduledRun starts the oldest waiting run when no other scheduled
// run is active and the inference slot is free. The lock is held while the job
// starts, so two callers never start two runs.
func (b *Bridge) dispatchScheduledRun() *AgentJob {
	s := &b.agents.sched
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 || s.activeLocked() || b.inferenceSlotBusy() || !b.agentSchedulerEnabled() {
		return nil
	}
	req := s.pending[0]
	s.pending = append(s.pending[:0], s.pending[1:]...)
	// A scheduled run is configured by an admin: it runs with admin privilege
	// and the agent's own egress rules, and approvals still gate its tools.
	j := b.startTriggeredAgentJob(context.Background(), req.agent, req.task, req.trigger)
	s.active = j
	s.setOutcomeLocked(req.seq, j.ID, "started")
	return j
}

// expirePendingLocked drops the runs that waited longer than
// scheduledRunPendingTTL; only the tick does this, on its own clock.
func (s *agentScheduler) expirePendingLocked(now time.Time) {
	kept := s.pending[:0]
	for _, req := range s.pending {
		if now.Sub(req.queuedAt) > scheduledRunPendingTTL {
			s.setOutcomeLocked(req.seq, "", fmt.Sprintf("skipped: the inference slot stayed busy for %d minutes", int(scheduledRunPendingTTL/time.Minute)))
			continue
		}
		kept = append(kept, req)
	}
	s.pending = kept
}

// noteScheduledJobState is called by the job runner when a job paused for
// approval or ended. For a scheduled or event job it updates the record and
// lets the next waiting run start.
func (b *Bridge) noteScheduledJobState(j *AgentJob) {
	trigger, id, agent := j.Trigger, j.ID, j.Agent // fixed when the job is created
	if trigger == "" || b.agents == nil {
		return
	}
	s := &b.agents.sched
	s.mu.Lock()
	// Read under the scheduler lock: a status read before it could be recorded
	// after a newer one, such as the pause for an approval after the expiry.
	status := agentJobState(j)
	previous := s.setOutcomeLocked(0, id, status)
	s.mu.Unlock()
	// Several paths can report the same end (the job's own goroutine, a
	// deny, an expiry). Only the first one that records it sends the message.
	if finishedAgentJobStatus[status] && previous != status {
		b.sendScheduledRunResult(trigger, agent, id, status)
	}
	b.dispatchScheduledRun()
}

// noteExpiredAgentJobs reports the jobs an expiry ended. A waiting job has no
// goroutine that could report it. The caller must not hold the scheduler lock.
func (b *Bridge) noteExpiredAgentJobs(jobs []*AgentJob) {
	for _, j := range jobs {
		b.noteScheduledJobState(j)
	}
}

// scheduledRunOutcomeKeys names the translated text of each end status.
var scheduledRunOutcomeKeys = map[string]string{
	"completed":  "telegram.agent_run_outcome.completed",
	"incomplete": "telegram.agent_run_outcome.incomplete",
	"failed":     "telegram.agent_run_outcome.failed",
	"cancelled":  "telegram.agent_run_outcome.cancelled",
	"expired":    "telegram.agent_run_outcome.expired",
}

// sendScheduledRunResult tells the admins how a scheduled or event run
// ended, in the bridge language. sendBridgeAlert sends only to the admins'
// private chats and does nothing without a bot token; the record keeps the
// outcome either way.
func (b *Bridge) sendScheduledRunResult(trigger, agent, jobID, status string) {
	ctx := context.Background()
	outcome := status
	if key := scheduledRunOutcomeKeys[status]; key != "" {
		outcome = trCtx(ctx, key)
	}
	b.sendBridgeAlert("agent-run-"+jobID, trCtx(ctx, "telegram.agent_scheduled_result",
		"trigger", trigger, "agent", agent, "outcome", outcome, "job", jobID))
}
