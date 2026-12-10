package main

import (
	"context"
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
func (b *Bridge) emitBridgeEvent(event, detail string) []*AgentJob {
	if b.agents == nil || event == "" {
		return nil
	}
	var started []*AgentJob
	needle := "event:" + strings.ToLower(strings.TrimSpace(event))
	for _, def := range b.agents.List() {
		for _, trig := range def.Triggers {
			if strings.EqualFold(strings.TrimSpace(trig), needle) {
				j := b.startDurableAgentJob(context.Background(), def.Name, "Event "+event+": "+detail, "")
				started = append(started, j)
				break
			}
		}
	}
	return started
}
func (b *Bridge) runScheduledAgentTick(now time.Time) []*AgentJob {
	if b.agents == nil {
		return nil
	}
	var started []*AgentJob
	hhmm := now.Format("15:04")
	for _, def := range b.agents.List() {
		for _, trig := range def.Triggers {
			t := strings.TrimSpace(trig)
			if t == "schedule:hourly" && now.Minute() == 0 {
				started = append(started, b.startDurableAgentJob(context.Background(), def.Name, "Scheduled hourly run", ""))
			} else if t == "schedule:daily:"+hhmm {
				started = append(started, b.startDurableAgentJob(context.Background(), def.Name, "Scheduled daily run", ""))
			}
		}
	}
	return started
}
