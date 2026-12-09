package main

import (
	"bytes"
	"context"
	"encoding/json"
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
}

var (
	researchMu    sync.Mutex
	researchJobs  = map[string]*ResearchJob{}
	researchOrder []string
)

func (b *Bridge) handleRouterResearch(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/router/research"), "/")
	if path == "" {
		switch r.Method {
		case http.MethodGet:
			researchMu.Lock()
			list := make([]*ResearchJob, 0, len(researchOrder))
			for _, id := range researchOrder {
				if j, ok := researchJobs[id]; ok {
					list = append(list, j)
				}
			}
			researchMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
		case http.MethodPost:
			var req struct {
				Query string `json:"query"`
				Model string `json:"model"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Query) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "query is required"})
				return
			}
			job := &ResearchJob{
				ID:        randID("res"),
				Query:     strings.TrimSpace(req.Query),
				Status:    "running",
				CreatedAt: time.Now().UTC().Format(time.RFC3339),
			}
			researchMu.Lock()
			if len(researchOrder) >= 10 {
				oldest := researchOrder[0]
				researchOrder = researchOrder[1:]
				delete(researchJobs, oldest)
			}
			researchJobs[job.ID] = job
			researchOrder = append(researchOrder, job.ID)
			researchMu.Unlock()

			b.goSafe("research_"+job.ID, func() { b.runResearchJob(job, strings.TrimSpace(req.Model)) })
			writeJSON(w, http.StatusAccepted, job)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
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
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "research job not found"})
		return
	}
	writeJSON(w, http.StatusOK, cp)
}

func (b *Bridge) runResearchJob(job *ResearchJob, model string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var contextNote string
	if !b.cfg.OfflineMode {
		if sr, err := webSearchDDG(ctx, job.Query); err == nil && sr != "" {
			contextNote = sr
		}
	}
	if model == "" {
		model = b.cfg.DefaultModel
	}
	prompt := "Summarize findings with clear sections and caveats for: " + job.Query
	if contextNote != "" {
		prompt += "\n\nWeb snippets:\n" + contextNote
	}
	body, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)

	report := rec.Body.String()
	var parsed map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &parsed) == nil {
		if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
			if c0, ok := choices[0].(map[string]any); ok {
				if msg, ok := c0["message"].(map[string]any); ok {
					if c, _ := msg["content"].(string); c != "" {
						report = c
					}
				}
			}
		}
	}
	researchMu.Lock()
	job.Report = report
	job.Status = "completed"
	job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	researchMu.Unlock()
}
