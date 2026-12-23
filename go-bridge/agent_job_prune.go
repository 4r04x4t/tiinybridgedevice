package main

import (
	"fmt"
	"os"
	"sort"
	"time"
)

// A job that waits for approval holds its task in memory and on flash until
// somebody answers, so waiting jobs are bounded too: only the newest
// maxWaitingAgentJobs keep waiting, and none waits longer than
// waitingAgentJobTTL. A job that loses its place is marked "expired", which is
// a finished status, so it is evicted with the other finished jobs.
const (
	maxWaitingAgentJobs = 20
	waitingAgentJobTTL  = 24 * time.Hour
)

// pruneAgentJobs bounds the job store in memory and on flash. It returns the
// jobs it expired, so a caller with a bridge can report them.
func pruneAgentJobs() []*AgentJob {
	adoptAgentJobFiles()
	expired := expireWaitingAgentJobs(time.Now())
	evictFinishedAgentJobs()
	return expired
}

type agedAgentJob struct {
	job     *AgentJob
	updated time.Time // zero when the record has no readable time: older than everything
}

// agentJobsByAge returns the jobs whose status matches, oldest first.
func agentJobsByAge(match func(status string) bool) []agedAgentJob {
	agentJobsMu.RLock()
	defer agentJobsMu.RUnlock()
	var matched []agedAgentJob
	for _, job := range agentJobsMap {
		job.mu.Lock()
		if match(job.Status) {
			updated, _ := time.Parse(time.RFC3339Nano, job.UpdatedAt)
			matched = append(matched, agedAgentJob{job, updated})
		}
		job.mu.Unlock()
	}
	sort.Slice(matched, func(i, k int) bool { return matched[i].updated.Before(matched[k].updated) })
	return matched
}

// expireWaitingAgentJobs ends the waiting jobs that are too old or too many
// and returns them. No goroutine runs a waiting job, so the caller reports
// them (Bridge.noteExpiredAgentJobs).
func expireWaitingAgentJobs(now time.Time) []*AgentJob {
	var expired []*AgentJob
	waiting := agentJobsByAge(func(status string) bool { return status == "waiting_approval" })
	surplus := len(waiting) - maxWaitingAgentJobs
	for i, entry := range waiting {
		reason := ""
		switch {
		case now.Sub(entry.updated) > waitingAgentJobTTL:
			reason = fmt.Sprintf("expired: not approved within %d hours", int(waitingAgentJobTTL.Hours()))
		case i < surplus:
			reason = fmt.Sprintf("expired: more than %d jobs were waiting for approval", maxWaitingAgentJobs)
		}
		if reason != "" && entry.job.expire(reason) {
			expired = append(expired, entry.job)
		}
	}
	return expired
}

// endOverdueAgentJobs expires the waiting jobs that are due and reports them.
// The first call also loads the jobs an earlier process left on flash: one that
// waits for approval must be listed and must expire after a restart too.
func (b *Bridge) endOverdueAgentJobs(now time.Time) {
	b.agentJobsAdopt.Do(adoptAgentJobFiles)
	b.noteExpiredAgentJobs(expireWaitingAgentJobs(now))
}

// expire ends a job that still waits for approval. The check and the change
// happen under the job's lock, so an approval that arrives at the same moment
// either wins or finds the job expired; it never does both. It reports
// whether this call expired the job.
func (j *AgentJob) expire(reason string) bool {
	j.mu.Lock()
	waiting := j.Status == "waiting_approval"
	if waiting {
		j.Status = "expired"
		j.Error = reason
		j.PendingArgs = ""
	}
	j.mu.Unlock()
	if waiting {
		saveAgentJobCheckpoint(j)
	}
	return waiting
}

// evictFinishedAgentJobs keeps the newest maxFinishedAgentJobs finished jobs
// and deletes the rest from memory and from flash.
func evictFinishedAgentJobs() {
	finished := agentJobsByAge(func(status string) bool { return finishedAgentJobStatus[status] })
	if len(finished) <= maxFinishedAgentJobs {
		return
	}
	agentJobsMu.Lock()
	defer agentJobsMu.Unlock()
	for _, old := range finished[:len(finished)-maxFinishedAgentJobs] {
		delete(agentJobsMap, old.job.ID)
		_ = os.Remove(agentJobFile(old.job.ID))
	}
}
