package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type AgentJob struct {
	ID          string             `json:"id"`
	Agent       string             `json:"agent"`
	Task        string             `json:"task"`
	Model       string             `json:"model,omitempty"`
	Status      string             `json:"status"` // queued|running|waiting_approval|completed|failed|cancelled
	Step        int                `json:"step"`
	PendingTool string             `json:"pending_tool,omitempty"`
	PendingArgs string             `json:"pending_args,omitempty"`
	Result      string             `json:"result,omitempty"`
	Error       string             `json:"error,omitempty"`
	UpdatedAt   string             `json:"updated_at"`
	Egress      string             `json:"egress,omitempty"` // "local" when the creator was local-only
	Steps       []AgentStep        `json:"steps,omitempty"`
	mu          sync.Mutex         `json:"-"`
	cancel      context.CancelFunc `json:"-"`
}

var (
	agentJobsMu  sync.RWMutex
	agentJobsMap = make(map[string]*AgentJob)
	agentJobsDir = filepath.Join(openWebUICredDir, "jobs")
)

func saveAgentJobCheckpoint(j *AgentJob) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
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

func loadAgentJobCheckpoint(id string) (*AgentJob, bool) {
	agentJobsMu.RLock()
	j, ok := agentJobsMap[id]
	agentJobsMu.RUnlock()
	if ok {
		return j, true
	}
	raw, err := os.ReadFile(filepath.Join(agentJobsDir, filepath.Base(id)+".json"))
	if err != nil {
		return nil, false
	}
	var loaded AgentJob
	if json.Unmarshal(raw, &loaded) != nil || loaded.ID == "" {
		return nil, false
	}
	agentJobsMu.Lock()
	agentJobsMap[loaded.ID] = &loaded
	agentJobsMu.Unlock()
	return &loaded, true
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
		ID:     fmt.Sprintf("job_%d", time.Now().UnixNano()),
		Agent:  agentName,
		Task:   task,
		Model:  model,
		Status: "queued",
	}
	if hasLocalEgress(ctx) {
		j.Egress = "local"
	}
	agentJobsMu.Lock()
	agentJobsMap[j.ID] = j
	agentJobsMu.Unlock()
	saveAgentJobCheckpoint(j)
	b.goSafe("agent_job_"+j.ID, func() {
		b.executeDurableAgentJob(j, false)
	})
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

	release, acquired := b.acquireInferenceSlot(ctx)
	if !acquired {
		j.mu.Lock()
		j.Status = "cancelled"
		j.mu.Unlock()
		saveAgentJobCheckpoint(j)
		return
	}
	trace, _ := b.runAgentLoop(ctx, j.Agent, j.Task, j.Model, j.ID, nil)
	release()

	j.mu.Lock()
	if j.Status != "cancelled" {
		j.Status = trace.Status
		j.Result = trace.Result
		j.Error = trace.Error
		j.Steps = append(j.Steps, trace.Steps...)
		j.Step = len(j.Steps)
	}
	j.mu.Unlock()
	saveAgentJobCheckpoint(j)
}

func (b *Bridge) handleRouterAgentJobs(w http.ResponseWriter, r *http.Request, rest string) {
	sub := strings.Trim(strings.TrimPrefix(rest, "jobs"), "/")
	if sub == "" {
		switch r.Method {
		case http.MethodGet:
			agentJobsMu.RLock()
			list := make([]*AgentJob, 0, len(agentJobsMap))
			for _, j := range agentJobsMap {
				list = append(list, j)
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
			j := b.startDurableAgentJob(r.Context(), req.Agent, req.Task, req.Model)
			writeJSON(w, http.StatusAccepted, j)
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
			b.goSafe("resume_"+j.ID, func() { b.executeDurableAgentJob(j, true) })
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
			writeJSON(w, http.StatusOK, map[string]any{"id": j.ID, "status": "cancelled"})
			return
		}
	}
	writeJSON(w, http.StatusOK, j)
}
