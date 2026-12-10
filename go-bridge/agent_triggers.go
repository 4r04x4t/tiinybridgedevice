package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (b *Bridge) handleRouterAgentTriggerRun(w http.ResponseWriter, r *http.Request, name string) {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	if _, ok := b.agents.Get(name); !ok {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "agent_not_found", "agent not found")
		return
	}
	var req struct {
		Task   string `json:"task"`
		Model  string `json:"model"`
		Async  bool   `json:"async"`
		Client string `json:"client"` // optional owner of an async job
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid JSON")
		return
	}
	if strings.TrimSpace(req.Task) == "" {
		req.Task = "Run triggered task"
	}
	if req.Async {
		b.startOwnedAgentJob(w, r, name, req.Task, req.Model, req.Client)
		return
	}
	trace, _ := b.runAgentLoop(r.Context(), name, req.Task, req.Model, w.Header().Get("X-Tiiny-Request-Id"), nil)
	writeJSON(w, http.StatusOK, trace)
}

// emitBridgeEvent queues a run for every agent with an "event:<event>"
// trigger and starts the first one if the scheduler may (see
// agent_scheduler.go). incident names the occurrence: the same incident
// starts a trigger once. Events: device_down, device_up (watchdog.go) and
// health_incident (health_registry.go). It never waits for the inference
// slot, and does nothing unless --agent-scheduler is on.
func (b *Bridge) emitBridgeEvent(event, detail, incident string) *AgentJob {
	event = strings.ToLower(strings.TrimSpace(event))
	if b.agents == nil || event == "" || !b.agentSchedulerEnabled() {
		return nil
	}
	trigger := "event:" + event
	now := time.Now()
	for _, def := range b.agents.List() {
		for _, raw := range def.Triggers {
			if strings.EqualFold(strings.TrimSpace(raw), trigger) {
				b.agents.sched.enqueue(scheduledRunRequest{
					agent:    def.Name,
					trigger:  trigger,
					task:     "Event " + event + ": " + detail,
					detail:   detail,
					incident: incident,
				}, now)
				break
			}
		}
	}
	return b.dispatchScheduledRun()
}
