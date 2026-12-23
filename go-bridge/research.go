package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

type ResearchJob struct {
	ID         string   `json:"id"`
	Query      string   `json:"query"`
	Status     string   `json:"status"`
	Report     string   `json:"report,omitempty"`
	Sources    []string `json:"sources,omitempty"`
	CreatedAt  string   `json:"created_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
	Error      string   `json:"error,omitempty"`
	// ToolsUnavailable says why the job did not search the web, in the
	// same shape as an agent run's tools_unavailable list.
	ToolsUnavailable []AgentToolUnavailable `json:"tools_unavailable,omitempty"`
}

// Research jobs run for up to two minutes and each one buffers a web search
// and a model reply, so only a few may run at once on the router; the table
// keeps the latest maxResearchJobs jobs.
const (
	maxRunningResearchJobs = 2
	maxResearchJobs        = 10
)

var (
	researchMu      sync.Mutex
	researchJobs    = map[string]*ResearchJob{}
	researchOrder   []string
	researchRunning int // jobs whose goroutine has not returned yet
)

// snapshotResearchJobs returns copies of all jobs, oldest first. Handlers
// encode these copies: a job itself keeps changing while its goroutine runs.
func snapshotResearchJobs() []ResearchJob {
	researchMu.Lock()
	defer researchMu.Unlock()
	list := make([]ResearchJob, 0, len(researchOrder))
	for _, id := range researchOrder {
		if job, ok := researchJobs[id]; ok {
			list = append(list, *job)
		}
	}
	return list
}

func (b *Bridge) handleRouterResearch(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/router/research"), "/")
	if path == "" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"jobs": snapshotResearchJobs()})
		case http.MethodPost:
			b.startResearchJob(w, r)
		default:
			writeMethodNotAllowed(w, "GET, POST")
		}
		return
	}

	researchMu.Lock()
	job, ok := researchJobs[path]
	var cp ResearchJob
	if ok {
		cp = *job
	}
	researchMu.Unlock()
	if !ok {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "research job not found")
		return
	}
	writeJSON(w, http.StatusOK, cp)
}

func (b *Bridge) startResearchJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query string `json:"query"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Query) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "query_required", "query is required")
		return
	}
	job := &ResearchJob{
		ID:        randID("res"),
		Query:     strings.TrimSpace(req.Query),
		Status:    "running",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		// Known before the job starts, so the 202 reply (and the Telegram
		// reply) already says when the job will not search the web.
		ToolsUnavailable: b.researchWebSearchUnavailable(r),
	}
	accepted := *job // copied before the job's goroutine can touch it
	if !admitResearchJob(job) {
		w.Header().Set("Retry-After", "30")
		writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", "research_busy",
			fmt.Sprintf("%d research jobs are already running; try again later", maxRunningResearchJobs))
		return
	}

	base := researchJobContext(r.Context(), b.clientTokenName(r))
	b.goSafe("research_"+job.ID, func() {
		defer finishResearchJob(job)
		b.runResearchJob(base, job, strings.TrimSpace(req.Model))
	})
	writeJSON(w, http.StatusAccepted, accepted)
}

// admitResearchJob takes a running slot and records job, or reports false
// when all slots are in use.
func admitResearchJob(job *ResearchJob) bool {
	researchMu.Lock()
	defer researchMu.Unlock()
	if researchRunning >= maxRunningResearchJobs {
		return false
	}
	researchRunning++
	if len(researchOrder) >= maxResearchJobs {
		evictOldestFinishedResearchJob()
	}
	researchJobs[job.ID] = job
	researchOrder = append(researchOrder, job.ID)
	return true
}

// evictOldestFinishedResearchJob drops the oldest job that is not running:
// a running job must stay reachable until it reports. Caller holds researchMu.
func evictOldestFinishedResearchJob() {
	for i, id := range researchOrder {
		if job, ok := researchJobs[id]; ok && job.Status == "running" {
			continue
		}
		researchOrder = append(researchOrder[:i], researchOrder[i+1:]...)
		delete(researchJobs, id)
		return
	}
}

// finishResearchJob frees the job's running slot. A job whose goroutine
// ended without a result (a panic) is marked failed instead of running forever.
func finishResearchJob(job *ResearchJob) {
	researchMu.Lock()
	defer researchMu.Unlock()
	researchRunning--
	if job.Status == "running" {
		job.Status, job.Error = "failed", "research job stopped unexpectedly"
		job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

// researchCallerKey carries the name of the client that started a research
// job, so that the job's own model call follows that client's route.
type researchCallerKey struct{}

// researchJobContext is the context a research job starts from. The job outlives
// the request, so it does not inherit the request context. It keeps the name
// of the calling client, the mark that the caller is limited to the local
// route (X-EGRESS: local or route mode local, see requestWantsLocalEgress),
// and the mark that the request acts for someone who is not an admin (a
// Telegram user without admin rights), so the job's own chat call cannot run
// an agent with admin privilege.
func researchJobContext(requestCtx context.Context, caller string) context.Context {
	ctx := context.WithValue(context.Background(), researchCallerKey{}, caller)
	if hasLocalEgress(requestCtx) {
		ctx = withLocalEgress(ctx)
	}
	if withheld, _ := requestCtx.Value(agentAdminWithheldKey{}).(bool); withheld {
		ctx = withoutAgentAdmin(ctx)
	}
	return ctx
}

// researchMaySearch reports whether a job started from ctx may search the
// web. A research job follows the same rule as an agent's web tools:
// --offline, or a caller limited to the local route, keeps it off the web; a
// caller in auto or cloud mode may search.
func (b *Bridge) researchMaySearch(ctx context.Context) bool {
	return !b.cfg.OfflineMode && !hasLocalEgress(ctx)
}

// researchReasonLocalHeader is the reason web search is unavailable to a
// request that sent X-EGRESS: local: its route mode may already allow it.
const researchReasonLocalHeader = "egress: the request sent X-EGRESS: local (send it without that header to allow web search)"

// researchWebSearchUnavailable says why a job started by r may not search the
// web, or returns nil when it may. The reason is --offline, or the caller's
// local route mode, or else the X-EGRESS: local header r sent (or that its
// in-process parent carried on).
func (b *Bridge) researchWebSearchUnavailable(r *http.Request) []AgentToolUnavailable {
	if b.researchMaySearch(r.Context()) {
		return nil
	}
	reason := b.egressBlockReason(r.Context())
	if reason == toolReasonCallerLocal && !b.routeModeIsLocal(r) {
		reason = researchReasonLocalHeader
	}
	return []AgentToolUnavailable{{Tool: "web_search", Reason: reason}}
}

// routeModeIsLocal reports whether the client of r is in local route mode.
func (b *Bridge) routeModeIsLocal(r *http.Request) bool {
	return b.routes != nil && b.routes.Get(b.clientTokenName(r)).Mode == routeModeLocal
}

// researchCloudRefusal is the error of a job that is limited to the local
// route by X-EGRESS: local while the calling client's route mode is cloud.
// The model call would now stay local (routesToCloud), but SPEC.md promises a
// failed job here. Route mode local cannot cause it.
func researchCloudRefusal(client string) string {
	return fmt.Sprintf("egress: the request sent X-EGRESS: local, but the route mode of client %q is cloud; the model was not called", client)
}

func (b *Bridge) runResearchJob(base context.Context, job *ResearchJob, model string) {
	ctx, cancel := context.WithTimeout(base, 2*time.Minute)
	defer cancel()

	report, failure := b.researchAnswer(ctx, job.Query, model)
	researchMu.Lock()
	job.Report, job.Error, job.Status = report, failure, "completed"
	if failure != "" {
		job.Status = "failed"
	}
	job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	researchMu.Unlock()
}

// researchAnswer asks the model for the report, with web snippets when the
// job may search the web. A job limited to the local route asks only the
// local model.
func (b *Bridge) researchAnswer(ctx context.Context, query, model string) (report, failure string) {
	prompt := "Summarize findings with clear sections and caveats for: " + query
	if b.researchMaySearch(ctx) {
		if sr, err := webSearchDDG(ctx, query); err == nil && sr != "" {
			prompt += "\n\nWeb snippets:\n" + sr
		}
	}
	if model == "" {
		model = b.cfg.DefaultModel
	}
	req := b.researchModelRequest(ctx, model, prompt)
	if client := b.clientTokenName(req); hasLocalEgress(ctx) && b.routes != nil && b.routes.Get(client).Mode == routeModeCloud {
		return "", researchCloudRefusal(client)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	return researchOutcome(rec.Code, rec.Body.Bytes())
}

// researchModelRequest is the job's in-process chat call. It names the
// calling client, so the call follows that client's route mode, and carries
// X-EGRESS: local for a job limited to the local route, so it gets no web tools.
func (b *Bridge) researchModelRequest(ctx context.Context, model, prompt string) *http.Request {
	body, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	})
	req := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	if caller, _ := ctx.Value(researchCallerKey{}).(string); caller != "" {
		req.Header.Set("X-Tiiny-Client", caller)
	}
	carryLocalEgress(ctx, req)
	return req
}

// researchOutcome turns the reply of the internal chat call into the job's
// report, or into its error when the call failed or gave no answer: an error
// or an empty reply must not be stored as the report of a job that "completed".
func researchOutcome(status int, raw []byte) (report, failure string) {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if status >= 400 {
		if parsed.Error.Message != "" {
			return "", fmt.Sprintf("model call failed (HTTP %d): %s", status, parsed.Error.Message)
		}
		return "", fmt.Sprintf("model call failed (HTTP %d)", status)
	}
	if len(parsed.Choices) > 0 && strings.TrimSpace(parsed.Choices[0].Message.Content) != "" {
		return parsed.Choices[0].Message.Content, ""
	}
	// The raw reply is not a report: a job without an answer failed.
	return "", "model call returned an empty answer"
}
