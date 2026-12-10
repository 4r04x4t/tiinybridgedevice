package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type AgentJob struct {
	ID          string             `json:"id"`
	Agent       string             `json:"agent"`
	Task        string             `json:"task"`
	Model       string             `json:"model,omitempty"`
	Status      string             `json:"status"` // queued|running|waiting_approval|completed|incomplete|failed|cancelled
	Step        int                `json:"step"`
	PendingTool string             `json:"pending_tool,omitempty"`
	PendingArgs string             `json:"pending_args,omitempty"`
	Result      string             `json:"result,omitempty"`
	Error       string             `json:"error,omitempty"`
	UpdatedAt   string             `json:"updated_at"`
	Egress      string             `json:"egress,omitempty"` // "local" when the creator was local-only
	Client      string             `json:"client,omitempty"` // creating client; empty for admin and system jobs
	Steps       []AgentStep        `json:"steps,omitempty"`
	mu          sync.Mutex         `json:"-"`
	cancel      context.CancelFunc `json:"-"`
	// runTask is the task as submitted. The recorded Task is redacted, so a job
	// loaded from flash after a restart only has the redacted text to run.
	runTask string
	// ToolsUnavailable is copied from the run: tools the agent lists but the
	// job could not use.
	ToolsUnavailable []AgentToolUnavailable `json:"tools_unavailable,omitempty"`
}

var (
	agentJobsMu  sync.RWMutex
	agentJobsMap = make(map[string]*AgentJob)
	agentJobsDir = filepath.Join(openWebUICredDir, "jobs")
	// agentJobsRunning counts job goroutines so that a caller (the tests, a
	// shutdown) can wait until none of them touches the job store any more.
	agentJobsRunning sync.WaitGroup
)

func saveAgentJobCheckpoint(j *AgentJob) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano) // sub-second: eviction sorts on it
	raw, err := json.MarshalIndent(j, "", "  ")
	j.mu.Unlock()
	if err != nil {
		return
	}
	if err := os.MkdirAll(agentJobsDir, 0700); err != nil {
		return
	}
	tmp := filepath.Join(agentJobsDir, j.ID+".json.tmp")
	dst := filepath.Join(agentJobsDir, j.ID+".json")
	if os.WriteFile(tmp, raw, 0600) == nil {
		_ = os.Rename(tmp, dst)
	}
}

// maxFinishedAgentJobs is how many completed, failed or cancelled jobs are
// kept in memory and on flash; older ones are evicted with their file.
const maxFinishedAgentJobs = 20

// maxAgentJobFileBytes bounds a checkpoint read. A record is far smaller: its
// text fields are cut when they are recorded.
const maxAgentJobFileBytes = 512 * 1024

var finishedAgentJobStatus = map[string]bool{"completed": true, "incomplete": true, "failed": true, "cancelled": true}

func agentJobFile(id string) string {
	return filepath.Join(agentJobsDir, filepath.Base(id)+".json")
}

func loadAgentJobCheckpoint(id string) (*AgentJob, bool) {
	agentJobsMu.RLock()
	j, ok := agentJobsMap[id]
	agentJobsMu.RUnlock()
	if ok {
		return j, true
	}
	loaded, ok := readAgentJobFile(id)
	if !ok {
		return nil, false
	}
	agentJobsMu.Lock()
	defer agentJobsMu.Unlock()
	if existing, ok := agentJobsMap[id]; ok {
		return existing, true
	}
	agentJobsMap[id] = loaded
	return loaded, true
}

// readAgentJobFile reads a checkpoint written by an earlier bridge process.
// Such a job has no goroutine any more, so unless it waits for approval (which
// can still be given) it is reported as failed instead of running forever.
func readAgentJobFile(id string) (*AgentJob, bool) {
	file, err := os.Open(agentJobFile(id))
	if err != nil {
		return nil, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxAgentJobFileBytes+1))
	if err != nil || len(raw) > maxAgentJobFileBytes {
		return nil, false
	}
	var loaded AgentJob
	if json.Unmarshal(raw, &loaded) != nil || loaded.ID == "" || loaded.ID != filepath.Base(id) {
		return nil, false
	}
	if !finishedAgentJobStatus[loaded.Status] && loaded.Status != "waiting_approval" {
		loaded.Status = "failed"
		loaded.Error = "interrupted by a bridge restart"
	}
	return &loaded, true
}

// pruneFinishedAgentJobs keeps the newest maxFinishedAgentJobs finished jobs
// and deletes the rest from memory and from flash.
func pruneFinishedAgentJobs() {
	adoptAgentJobFiles()
	type finishedJob struct{ id, updatedAt string }
	var finished []finishedJob
	agentJobsMu.Lock()
	defer agentJobsMu.Unlock()
	for id, job := range agentJobsMap {
		job.mu.Lock()
		if finishedAgentJobStatus[job.Status] {
			finished = append(finished, finishedJob{id, job.UpdatedAt})
		}
		job.mu.Unlock()
	}
	if len(finished) <= maxFinishedAgentJobs {
		return
	}
	sort.Slice(finished, func(i, k int) bool { return finished[i].updatedAt < finished[k].updatedAt })
	for _, old := range finished[:len(finished)-maxFinishedAgentJobs] {
		delete(agentJobsMap, old.id)
		_ = os.Remove(agentJobFile(old.id))
	}
}

// adoptAgentJobFiles loads checkpoints left by an earlier process so that
// they count towards the limit, and removes checkpoints that cannot be read.
func adoptAgentJobFiles() {
	entries, err := os.ReadDir(agentJobsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "job_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if _, ok := loadAgentJobCheckpoint(strings.TrimSuffix(name, ".json")); !ok {
			_ = os.Remove(filepath.Join(agentJobsDir, name))
		}
	}
}

func toolNeedsApproval(def AgentDefinition, tool string) bool {
	for _, a := range def.Approvals {
		if a == tool {
			return true
		}
	}
	return false
}

func (b *Bridge) startDurableAgentJob(ctx context.Context, agentName, task, model string) *AgentJob {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	j := &AgentJob{
		ID:      randID("job"), // unguessable: the id is all a client needs to ask for a job
		Agent:   agentName,
		Task:    redactForRecord(task, maxAgentTaskRecordBytes),
		Model:   model,
		Status:  "queued",
		runTask: truncateForRecord(task, maxAgentTaskRecordBytes),
	}
	j.Client, _ = ctx.Value(requestClientNameKey{}).(string)
	if hasLocalEgress(ctx) {
		j.Egress = "local"
	}
	agentJobsMu.Lock()
	agentJobsMap[j.ID] = j
	agentJobsMu.Unlock()
	saveAgentJobCheckpoint(j)
	pruneFinishedAgentJobs()
	b.runAgentJobAsync("agent_job_"+j.ID, j, false)
	return j
}

func (b *Bridge) executeDurableAgentJob(j *AgentJob, approvedPending bool) {
	ctx, cancel := context.WithCancel(context.Background())
	j.mu.Lock()
	j.cancel = cancel
	j.Status = "running"
	pendingTool := j.PendingTool
	j.PendingTool = ""
	j.PendingArgs = ""
	j.mu.Unlock()
	saveAgentJobCheckpoint(j)

	// Jobs are created through the admin-only job route. Tools listed in the
	// agent's approvals stay blocked until an admin approves the job.
	ctx = withAgentPrivilege(ctx, agentPrivilege{admin: true, approved: approvedPending})
	if j.Egress == "local" {
		ctx = withLocalEgress(ctx) // the creating request was local-only
	}
	def, ok := b.agents.Get(j.Agent)
	if !ok {
		def = AgentDefinition{Name: j.Agent, MaxSteps: defaultAgentSteps, Egress: "local"}
	}
	if !approvedPending && len(def.Approvals) > 0 && pendingTool == "" {
		// Pause before the run: the approval covers the gated tools of this job.
		j.mu.Lock()
		j.Status = "waiting_approval"
		j.PendingTool = strings.Join(def.Approvals, ", ")
		j.PendingArgs = j.Task
		j.Step++
		j.mu.Unlock()
		saveAgentJobCheckpoint(j)
		return
	}
	if approvedPending && pendingTool != "" {
		j.mu.Lock()
		j.Step++
		j.Steps = append(j.Steps, AgentStep{Step: j.Step, Kind: "approval", Tool: pendingTool, Output: "approved by admin"})
		j.mu.Unlock()
		saveAgentJobCheckpoint(j)
	}

	// The loop takes the inference slot per model call; holding it here as
	// well would block every tool that runs inference itself.
	trace, _ := b.runAgentLoop(ctx, j.Agent, j.taskToRun(), j.Model, j.ID, nil)

	j.mu.Lock()
	if j.Status != "cancelled" {
		j.Status = trace.Status
		j.Result = truncateForRecord(trace.Result, maxAgentResultRecordBytes)
		j.Error = trace.Error
		j.Steps = append(j.Steps, trace.Steps...)
		j.ToolsUnavailable = trace.ToolsUnavailable
		j.Step = len(j.Steps)
	}
	j.mu.Unlock()
	saveAgentJobCheckpoint(j)
	pruneFinishedAgentJobs()
}

func (b *Bridge) handleRouterAgentJobs(w http.ResponseWriter, r *http.Request, rest string) {
	sub := strings.Trim(strings.TrimPrefix(rest, "jobs"), "/")
	if sub == "" {
		switch r.Method {
		case http.MethodGet:
			agentJobsMu.RLock()
			list := make([]json.RawMessage, 0, len(agentJobsMap))
			for _, j := range agentJobsMap {
				list = append(list, j.snapshotJSON())
			}
			agentJobsMu.RUnlock()
			writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
		case http.MethodPost:
			var req struct {
				Agent string `json:"agent"`
				Task  string `json:"task"`
				Model string `json:"model"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Task) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "task required"})
				return
			}
			if req.Agent == "" {
				req.Agent = "web"
			}
			if rejectOversizedJobTask(w, req.Task) {
				return
			}
			j := b.startDurableAgentJob(r.Context(), req.Agent, req.Task, req.Model)
			writeJSON(w, http.StatusAccepted, j.snapshotJSON())
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	parts := strings.Split(sub, "/")
	j, ok := loadAgentJobCheckpoint(parts[0])
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	if len(parts) == 2 && r.Method == http.MethodPost {
		switch parts[1] {
		case "approve", "resume":
			j.mu.Lock()
			waiting := j.Status == "waiting_approval"
			if waiting {
				j.Status = "resuming"
			}
			j.mu.Unlock()
			if !waiting {
				writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "job_not_waiting", "only a job that is waiting for approval can be approved")
				return
			}
			b.runAgentJobAsync("resume_"+j.ID, j, true)
			writeJSON(w, http.StatusOK, map[string]any{"id": j.ID, "status": "resuming"})
			return
		case "deny", "cancel":
			j.mu.Lock()
			if j.cancel != nil {
				j.cancel()
			}
			j.Status = "cancelled"
			j.mu.Unlock()
			saveAgentJobCheckpoint(j)
			pruneFinishedAgentJobs()
			writeJSON(w, http.StatusOK, map[string]any{"id": j.ID, "status": "cancelled"})
			return
		}
	}
	writeJSON(w, http.StatusOK, j.snapshotJSON())
}

// rejectOversizedJobTask refuses a task that would be cut when the job is
// recorded: a durable job runs the recorded task, so cutting it silently
// would run something other than what was asked.
func rejectOversizedJobTask(w http.ResponseWriter, task string) bool {
	if len(task) <= maxAgentTaskRecordBytes {
		return false
	}
	writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "task_too_long",
		fmt.Sprintf("a durable job task may be at most %d bytes", maxAgentTaskRecordBytes))
	return true
}

func (b *Bridge) runAgentJobAsync(name string, j *AgentJob, approved bool) {
	agentJobsRunning.Add(1)
	b.goSafe(name, func() {
		defer agentJobsRunning.Done()
		b.executeDurableAgentJob(j, approved)
	})
}

func (j *AgentJob) taskToRun() string {
	if j.runTask != "" {
		return j.runTask
	}
	return j.Task
}

// snapshotJSON marshals the job under its lock: the job goroutine keeps
// writing to it while clients read it.
func (j *AgentJob) snapshotJSON() json.RawMessage {
	j.mu.Lock()
	defer j.mu.Unlock()
	raw, _ := json.Marshal(j)
	return raw
}

// agentJobVisibleTo reports whether the caller may read the job: an admin
// reads every job, any other caller only the jobs its own client created.
func agentJobVisibleTo(ctx context.Context, j *AgentJob) bool {
	if agentPrivilegeFrom(ctx).admin {
		return true
	}
	caller, _ := ctx.Value(requestClientNameKey{}).(string)
	j.mu.Lock()
	defer j.mu.Unlock()
	return caller != "" && j.Client == caller
}
