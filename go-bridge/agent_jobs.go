package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

type AgentJob struct {
	ID          string             `json:"id"`
	Agent       string             `json:"agent"`
	Task        string             `json:"task"`
	Model       string             `json:"model,omitempty"`
	Status      string             `json:"status"` // queued|running|waiting_approval|completed|incomplete|failed|cancelled|expired
	Step        int                `json:"step"`
	PendingTool string             `json:"pending_tool,omitempty"`
	PendingArgs string             `json:"pending_args,omitempty"`
	Result      string             `json:"result,omitempty"`
	Error       string             `json:"error,omitempty"`
	UpdatedAt   string             `json:"updated_at"`
	Egress      string             `json:"egress,omitempty"`  // "local" when the creator was local-only
	Client      string             `json:"client,omitempty"`  // creating client; empty for admin and system jobs
	Trigger     string             `json:"trigger,omitempty"` // schedule or event trigger that started the job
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

// maxFinishedAgentJobs is how many completed, failed, cancelled or expired
// jobs are kept in memory and on flash; older ones are evicted with their file.
const maxFinishedAgentJobs = 20

// maxAgentJobFileBytes bounds a checkpoint read. A record is far smaller: its
// text fields are cut when they are recorded.
const maxAgentJobFileBytes = 512 * 1024

var finishedAgentJobStatus = map[string]bool{"completed": true, "incomplete": true, "failed": true, "cancelled": true, "expired": true}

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

// toolNeedsApproval: a tool listed in def.Approvals, or an external tool that
// an admin did not pin with no_approval.
func toolNeedsApproval(def AgentDefinition, tool string) bool {
	for _, a := range def.Approvals {
		if a == tool {
			return true
		}
	}
	return extToolIsGated(tool)
}

// extToolIsGated reports whether an external tool needs an approved job.
func extToolIsGated(tool string) bool {
	if !isExtMCPToolName(tool) {
		return false
	}
	def, _ := extMCP.Lookup(tool)
	return !def.NoApproval
}

// jobApprovalTools are the tools an admin approves for one job: the agent's
// approvals and its gated external tools, each once.
func jobApprovalTools(def AgentDefinition) []string {
	out := append([]string{}, def.Approvals...)
	for _, tool := range def.Tools {
		if extToolIsGated(tool) && !slices.Contains(out, tool) {
			out = append(out, tool)
		}
	}
	return out
}

// defHasGatedExtTools reports whether def uses an external tool that needs an
// approved job, so a durable job pauses even when def.Approvals is empty.
func defHasGatedExtTools(def AgentDefinition) bool {
	for _, tool := range def.Tools {
		if extToolIsGated(tool) {
			return true
		}
	}
	return false
}

func (b *Bridge) startDurableAgentJob(ctx context.Context, agentName, task, model string) *AgentJob {
	return b.startAgentJobWithTrigger(ctx, agentName, task, model, "")
}

// startTriggeredAgentJob starts a system job for a schedule or event trigger.
func (b *Bridge) startTriggeredAgentJob(ctx context.Context, agentName, task, trigger string) *AgentJob {
	return b.startAgentJobWithTrigger(ctx, agentName, task, "", trigger)
}

func (b *Bridge) startAgentJobWithTrigger(ctx context.Context, agentName, task, model, trigger string) *AgentJob {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	j := &AgentJob{
		ID:      randID("job"), // unguessable: the id is all a client needs to ask for a job
		Agent:   agentName,
		Task:    redactForRecord(task, maxAgentTaskRecordBytes),
		Model:   model,
		Status:  "queued",
		Trigger: trigger,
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
	if expired := pruneAgentJobs(); len(expired) > 0 {
		// The scheduler may call this with its lock held, and reporting an
		// expired scheduled job takes that lock, so it is reported apart.
		b.goSafe("agent-jobs-expired", func() { b.noteExpiredAgentJobs(expired) })
	}
	b.runAgentJobAsync("agent_job_"+j.ID, j, false)
	return j
}

func (b *Bridge) executeDurableAgentJob(j *AgentJob, approvedPending bool) {
	ctx, cancel := context.WithCancel(context.Background())
	pendingTool, ok := j.beginRun(approvedPending, cancel)
	if !ok {
		cancel() // a deny or an expiry won the race: the job does no work
		return
	}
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
	if !approvedPending && (len(def.Approvals) > 0 || defHasGatedExtTools(def)) && pendingTool == "" {
		// Pause before the run: the approval covers the gated tools of this job.
		j.pauseForApproval(jobApprovalTools(def))
		saveAgentJobCheckpoint(j)
		b.noteScheduledJobState(j)
		return
	}
	if approvedPending && pendingTool != "" {
		j.recordStepIfRunning(AgentStep{Kind: "approval", Tool: pendingTool, Output: "approved by admin"})
		saveAgentJobCheckpoint(j)
	}

	// The loop takes the inference slot per model call; holding it here as
	// well would block every tool that runs inference itself.
	trace, _ := b.runAgentLoop(ctx, j.Agent, j.taskToRun(), j.Model, j.ID, nil)

	j.mu.Lock()
	if j.Status == "running" {
		j.Status = trace.Status
		j.Result = truncateForRecord(trace.Result, maxAgentResultRecordBytes)
		j.Error = trace.Error
		j.Steps = append(j.Steps, trace.Steps...)
		j.ToolsUnavailable = trace.ToolsUnavailable
		j.Step = len(j.Steps)
	}
	j.mu.Unlock()
	saveAgentJobCheckpoint(j)
	b.noteExpiredAgentJobs(pruneAgentJobs())
	b.noteScheduledJobState(j)
}

// beginRun moves the job to "running" if it is still in the state its starter
// left it in: "queued" for a new job, "resuming" after an approval. The check
// and the change happen under the job's lock, so a deny that lands before the
// goroutine starts is never overwritten and the job does no work.
func (j *AgentJob) beginRun(approved bool, cancel context.CancelFunc) (pendingTool string, ok bool) {
	want := "queued"
	if approved {
		want = "resuming"
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Status != want {
		return "", false
	}
	j.cancel = cancel
	j.Status = "running"
	pendingTool = j.PendingTool
	j.PendingTool = ""
	j.PendingArgs = ""
	return pendingTool, true
}

// pauseForApproval parks a running job until an admin approves it. A job that
// was denied in the meantime stays cancelled.
func (j *AgentJob) pauseForApproval(approvals []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Status != "running" {
		return
	}
	j.Status = "waiting_approval"
	j.PendingTool = strings.Join(approvals, ", ")
	j.PendingArgs = j.Task
	j.Step++
}

// recordStepIfRunning appends a step to a job that has not been stopped.
func (j *AgentJob) recordStepIfRunning(step AgentStep) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Status != "running" {
		return
	}
	j.Step++
	step.Step = j.Step
	j.Steps = append(j.Steps, step)
}

func (b *Bridge) handleRouterAgentJobs(w http.ResponseWriter, r *http.Request, rest string) {
	sub := strings.Trim(strings.TrimPrefix(rest, "jobs"), "/")
	if sub == "" {
		b.noteExpiredAgentJobs(expireWaitingAgentJobs(time.Now()))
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
			b.createAgentJob(w, r)
		default:
			writeMethodNotAllowed(w, "GET, POST")
		}
		return
	}
	parts := strings.Split(sub, "/")
	j, ok := loadAgentJobCheckpoint(parts[0])
	if !ok {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "job_not_found", "job not found")
		return
	}
	b.noteExpiredAgentJobs(expireWaitingAgentJobs(time.Now())) // an approval must not revive a job that waited too long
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
			b.cancelAgentJob(w, j)
			return
		}
	}
	writeJSON(w, http.StatusOK, j.snapshotJSON())
}

// cancelAgentJob handles POST /router/agents/jobs/<id>/deny and /cancel.
func (b *Bridge) cancelAgentJob(w http.ResponseWriter, j *AgentJob) {
	j.mu.Lock()
	before := j.Status
	finished := finishedAgentJobStatus[before]
	if !finished {
		if j.cancel != nil {
			j.cancel()
		}
		j.Status = "cancelled"
	}
	j.mu.Unlock()
	if finished {
		// The stored result says what happened; a late deny must not rewrite it.
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "job_finished", "the job has already finished")
		return
	}
	saveAgentJobCheckpoint(j)
	b.noteExpiredAgentJobs(pruneAgentJobs())
	if before != "running" {
		// A running job reports its own end; a waiting, queued or resuming
		// one does no more work, so the cancel reports it here.
		b.noteScheduledJobState(j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": j.ID, "status": "cancelled"})
}

// createAgentJob handles POST /router/agents/jobs.
func (b *Bridge) createAgentJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Agent  string `json:"agent"`
		Task   string `json:"task"`
		Model  string `json:"model"`
		Client string `json:"client"` // optional owner: the client that may poll the job
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Task) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_task", "task required")
		return
	}
	if req.Agent == "" {
		req.Agent = "web"
	}
	b.startOwnedAgentJob(w, r, req.Agent, req.Task, req.Model, req.Client)
}

// startOwnedAgentJob is the shared end of the admin routes that create a job:
// it checks the task and the owner, starts the job and answers 202.
func (b *Bridge) startOwnedAgentJob(w http.ResponseWriter, r *http.Request, agent, task, model, owner string) {
	if rejectOversizedJobTask(w, task) {
		return
	}
	ctx, err := jobOwnerContext(r.Context(), owner)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_client", err.Error())
		return
	}
	j := b.startDurableAgentJob(ctx, agent, task, model)
	writeJSON(w, http.StatusAccepted, j.snapshotJSON())
}

// maxJobOwnerBytes bounds the client name an admin names as the owner of a job.
const maxJobOwnerBytes = 64

// jobOwnerContext records the named client as the creator of the job that is
// about to start: only admin routes create jobs, so without it no client
// token could ever read one with job_status or job_result. An empty name
// keeps the caller of the request as the owner.
func jobOwnerContext(ctx context.Context, owner string) (context.Context, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	if owner == "" {
		return ctx, nil
	}
	invalid := func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
	if len(owner) > maxJobOwnerBytes || strings.ContainsFunc(owner, invalid) {
		return ctx, fmt.Errorf("client must be one client name of at most %d bytes", maxJobOwnerBytes)
	}
	return context.WithValue(ctx, requestClientNameKey{}, owner), nil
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
