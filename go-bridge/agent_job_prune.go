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

// pruneAgentJobs bounds the job store in memory and on flash.
func pruneAgentJobs() {
	adoptAgentJobFiles()
	expireWaitingAgentJobs(time.Now())
	evictFinishedAgentJobs()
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

// expireWaitingAgentJobs ends the waiting jobs that are too old or too many.
func expireWaitingAgentJobs(now time.Time) {
	waiting := agentJobsByAge(func(status string) bool { return status == "waiting_approval" })
	surplus := len(waiting) - maxWaitingAgentJobs
	for i, entry := range waiting {
		switch {
		case now.Sub(entry.updated) > waitingAgentJobTTL:
			entry.job.expire(fmt.Sprintf("expired: not approved within %d hours", int(waitingAgentJobTTL.Hours())))
		case i < surplus:
			entry.job.expire(fmt.Sprintf("expired: more than %d jobs were waiting for approval", maxWaitingAgentJobs))
		}
	}
}

// expire ends a job that still waits for approval. The check and the change
// happen under the job's lock, so an approval that arrives at the same moment
// either wins or finds the job expired; it never does both.
func (j *AgentJob) expire(reason string) {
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
