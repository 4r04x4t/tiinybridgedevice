package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (b *Bridge) handleA2AAgentCard(w http.ResponseWriter, r *http.Request) {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	var skills []map[string]any
	for _, a := range b.agents.List() {
		skills = append(skills, map[string]any{
			"id":          a.Name,
			"name":        a.Name,
			"description": a.Description,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":        "tiiny-bridge",
		"description": "Tiiny Local Bridge Agent Runtime",
		"version":     bridgeVersion,
		"url":         "/a2a/tasks",
		"capabilities": map[string]any{
			"streaming": true,
		},
		"skills": skills,
	})
}
func (b *Bridge) handleA2ATask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	var req struct {
		ID    string `json:"id"`
		Agent string `json:"agent"`
		Task  string `json:"task"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Task) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_task", "task required")
		return
	}
	if req.Agent == "" {
		req.Agent = "web"
	}
	tr, _ := b.runAgentLoop(r.Context(), req.Agent, req.Task, "", req.ID, nil)
	writeJSON(w, http.StatusOK, addToolsUnavailable(map[string]any{
		"id":     tr.ID,
		"status": tr.Status,
		"result": tr.Result,
		"tokens": tr.TotalTokens,
	}, tr))
}

func (b *Bridge) handleRouterTiinyNativeAgents(w http.ResponseWriter, r *http.Request) {
	base := b.activeDeviceURL()
	if base == nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "device_ip_not_configured", "no device IP configured")
		return
	}
	code, raw, err := b.callDevice(r.Context(), base, http.MethodGet, "/agents", "agents.api.tiiny", nil)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "tiiny_unreachable", err.Error())
		return
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		parsed = string(raw)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status_code": code, "tiiny_native_agents": parsed})
}

func (b *Bridge) mcpAgentResources() []map[string]any {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	var out []map[string]any
	for _, a := range b.agents.List() {
		out = append(out, map[string]any{
			"uri":         mcpAgentResourceScheme + a.Name,
			"name":        a.Name,
			"description": truncateForRecord(a.Description, maxMCPDescriptionBytes),
			"mimeType":    "application/json",
		})
	}
	return out
}
func (b *Bridge) mcpAgentPrompts() []map[string]any {
	if b.agents == nil {
		b.agents = newAgentStore()
	}
	var out []map[string]any
	for _, a := range b.agents.List() {
		out = append(out, map[string]any{
			"name":        mcpAgentPromptPrefix + a.Name,
			"description": truncateForRecord(a.Description, maxMCPDescriptionBytes),
			"arguments":   mcpAgentPromptArguments(),
		})
	}
	return out
}
