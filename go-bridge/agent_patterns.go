package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type MultiAgentResult struct {
	Pattern     string   `json:"pattern"`
	Plan        []string `json:"plan,omitempty"`
	WorkerRuns  []string `json:"worker_runs,omitempty"`
	FinalAnswer string   `json:"final_answer"`
	TotalTokens int      `json:"total_tokens"`
	ExtraTokens int      `json:"extra_tokens,omitempty"`
}

func (b *Bridge) runPlannerWorkerReviewer(ctx context.Context, task, plannerModel, workerModel, reviewerModel string, hybridPlanner bool) (*MultiAgentResult, error) {
	if !hybridPlanner && isCloudClaudeModel(plannerModel) {
		plannerModel = b.cfg.DefaultModel
	}
	planTrace, _ := b.runAgentLoop(ctx, "briefing", "Split this task into 2 short numbered subtasks:\n"+task, plannerModel, "", nil)
	subtasks := splitPlanLines(planTrace.Result)
	if len(subtasks) == 0 {
		subtasks = []string{task}
	}

	var workerOutputs []string
	totalTok := planTrace.TotalTokens
	for _, sub := range subtasks {
		wt, _ := b.runAgentLoop(ctx, "inbox", sub, workerModel, "", nil)
		totalTok += wt.TotalTokens
		workerOutputs = append(workerOutputs, wt.Result)
	}

	reviewPrompt := fmt.Sprintf("Goal: %s\n\nWorker outputs:\n%s\n\nVerify and produce the final answer.", task, strings.Join(workerOutputs, "\n---\n"))
	revTrace, _ := b.runAgentLoop(ctx, "code-review", reviewPrompt, reviewerModel, "", nil)
	totalTok += revTrace.TotalTokens

	return &MultiAgentResult{
		Pattern:     "planner_worker_reviewer",
		Plan:        subtasks,
		WorkerRuns:  workerOutputs,
		FinalAnswer: revTrace.Result,
		TotalTokens: totalTok,
	}, nil
}

func splitPlanLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func (b *Bridge) runDebateVerify(ctx context.Context, task, modelA, modelB, judgeModel string) (*MultiAgentResult, error) {
	tA, _ := b.runAgentLoop(ctx, "research", task, modelA, "", nil)
	tB, _ := b.runAgentLoop(ctx, "research", task, modelB, "", nil)
	judgePrompt := fmt.Sprintf("Task: %s\n\nAnswer A (%s):\n%s\n\nAnswer B (%s):\n%s\n\nJudge which is more accurate and give the final verified answer.",
		task, tA.Model, tA.Result, tB.Model, tB.Result)
	tJ, _ := b.runAgentLoop(ctx, "code-review", judgePrompt, judgeModel, "", nil)
	extra := tB.TotalTokens + tJ.TotalTokens
	return &MultiAgentResult{
		Pattern:     "debate_verify",
		WorkerRuns:  []string{tA.Result, tB.Result},
		FinalAnswer: tJ.Result,
		TotalTokens: tA.TotalTokens + extra,
		ExtraTokens: extra,
	}, nil
}

func (b *Bridge) handleRouterAgentPattern(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Pattern       string `json:"pattern"`
		Task          string `json:"task"`
		PlannerModel  string `json:"planner_model"`
		WorkerModel   string `json:"worker_model"`
		ReviewerModel string `json:"reviewer_model"`
		HybridPlanner bool   `json:"hybrid_planner"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Task) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "task required"})
		return
	}
	switch req.Pattern {
	case "debate_verify":
		res, _ := b.runDebateVerify(r.Context(), req.Task, req.PlannerModel, req.WorkerModel, req.ReviewerModel)
		writeJSON(w, http.StatusOK, res)
	default:
		res, _ := b.runPlannerWorkerReviewer(r.Context(), req.Task, req.PlannerModel, req.WorkerModel, req.ReviewerModel, req.HybridPlanner)
		writeJSON(w, http.StatusOK, res)
	}
}

