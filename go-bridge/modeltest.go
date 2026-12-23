package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"time"
)

type ModelTestPrompt struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	Expect string `json:"expect,omitempty"`
}

type ModelTestResult struct {
	Model            string  `json:"model"`
	PromptName       string  `json:"prompt_name"`
	Status           int     `json:"status"`
	LatencyMS        int64   `json:"latency_ms"`
	CompletionTokens int64   `json:"completion_tokens"`
	TokensPerSec     float64 `json:"tokens_per_sec"`
	Passed           bool    `json:"passed"`
	Excerpt          string  `json:"excerpt,omitempty"`
	Error            string  `json:"error,omitempty"`
}

type ModelTestRun struct {
	ID         string            `json:"run_id"`
	Suite      string            `json:"suite"`
	Models     []string          `json:"models"`
	Status     string            `json:"status"`
	StartedAt  string            `json:"started_at"`
	FinishedAt string            `json:"finished_at,omitempty"`
	Current    string            `json:"current,omitempty"`
	Results    []ModelTestResult `json:"results"`
	Error      string            `json:"error,omitempty"`
	prompts    []ModelTestPrompt
	timeout    time.Duration
	cancel     context.CancelFunc
	subs       map[chan string]struct{}
}

var (
	modelTestMu     sync.Mutex
	modelTestRuns   = map[string]*ModelTestRun{}
	modelTestOrder  []string
	modelTestActive bool
)

var builtinTestSuites = map[string][]ModelTestPrompt{
	"smoke": {
		{Name: "alive", Prompt: "Reply with just: OK", Expect: `(?i)\bok\b`},
	},
	"multilingual": {
		{Name: "hungarian", Prompt: "Írj egy rövid mondatot magyarul az árvíztűrő tükörfúrógépről.", Expect: `(?i)(árvíz|tükör|magyar|\w+)`},
	},
	"coding": {
		{Name: "go_reverse", Prompt: "Write a short Go function to reverse a slice.", Expect: `func`},
	},
	"coding-agent": {
		{Name: "tool_call_json", Prompt: "Respond with a JSON object calling tool read_file with path \"main.go\".", Expect: `read_file`},
		{Name: "multi_file_plan", Prompt: "List a 2-step edit plan for files a.go and b.go.", Expect: `(?i)(a\.go|b\.go|step)`},
	},
	"reasoning": {
		{Name: "widgets", Prompt: "If 3 machines take 3 minutes to make 3 widgets, how many minutes do 100 machines take to make 100 widgets? Reply with the number.", Expect: `\b3\b`},
	},
}

// snapshotModelTestRuns returns copies of all runs, oldest first. Handlers
// encode these copies: a run itself keeps changing while it executes.
func snapshotModelTestRuns() []ModelTestRun {
	modelTestMu.Lock()
	runs := make([]*ModelTestRun, 0, len(modelTestOrder))
	for _, id := range modelTestOrder {
		if run, ok := modelTestRuns[id]; ok {
			runs = append(runs, run)
		}
	}
	modelTestMu.Unlock()
	list := make([]ModelTestRun, 0, len(runs))
	for _, run := range runs {
		list = append(list, snapshotModelTestRun(run))
	}
	return list
}

func (b *Bridge) handleRouterModelTest(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/router/modeltest")
	path = strings.Trim(path, "/")

	if path == "" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"runs": snapshotModelTestRuns()})
		case http.MethodPost:
			b.startModelTestRun(w, r)
		default:
			writeMethodNotAllowed(w, "GET, POST")
		}
		return
	}

	parts := strings.Split(path, "/")
	runID := parts[0]
	isEvents := len(parts) == 2 && parts[1] == "events"
	isRerun := len(parts) == 2 && parts[1] == "rerun"

	modelTestMu.Lock()
	run, ok := modelTestRuns[runID]
	modelTestMu.Unlock()
	if !ok {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "modeltest run not found")
		return
	}

	if isEvents {
		b.streamModelTestEvents(w, r, run)
		return
	}
	if isRerun {
		b.rerunModelTestRun(w, r, run)
		return
	}
	switch r.Method {
	case http.MethodGet:
		switch r.URL.Query().Get("format") {
		case "markdown":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte(formatModelTestMarkdown(run)))
			return
		case "csv":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			snapshot := snapshotModelTestRun(run)
			_ = writeModelTestCSV(w, buildModelLeaderboard(&snapshot, r.URL.Query().Get("sort")))
			return
		case "leaderboard":
			snapshot := snapshotModelTestRun(run)
			writeJSON(w, http.StatusOK, map[string]any{"leaderboard": buildModelLeaderboard(&snapshot, r.URL.Query().Get("sort"))})
			return
		case "regression":
			b.writeModelTestRegression(w, r, run)
			return
		}
		writeJSON(w, http.StatusOK, snapshotModelTestRun(run))
	case http.MethodDelete:
		cancelModelTestRun(w, run)
	default:
		writeMethodNotAllowed(w, "GET, DELETE")
	}
}

func (b *Bridge) startModelTestRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Models        []string          `json:"models"`
		Suite         string            `json:"suite"`
		Prompts       []ModelTestPrompt `json:"prompts"`
		TimeoutPerSec int               `json:"timeout_per_sec"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON body")
		return
	}
	if len(req.Models) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "models_required", "models array is required")
		return
	}
	prompts := req.Prompts
	suite := strings.TrimSpace(req.Suite)
	if len(prompts) == 0 {
		if suite == "" {
			suite = "smoke"
		}
		p, ok := builtinTestSuites[suite]
		if !ok {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "unknown_suite", "unknown suite (use smoke|multilingual|coding|coding-agent|reasoning)")
			return
		}
		prompts = p
	}
	if req.TimeoutPerSec <= 0 {
		req.TimeoutPerSec = 45
	}

	run, err := b.beginModelTestRun(r.Context(), req.Models, suite, prompts, time.Duration(req.TimeoutPerSec)*time.Second)
	if err != nil {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "modeltest_busy", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": run.ID, "status": "running"})
}

// beginModelTestRun starts a run that outlives the request behind requestCtx;
// it keeps only that request's limit to the local route.
func (b *Bridge) beginModelTestRun(requestCtx context.Context, models []string, suite string, prompts []ModelTestPrompt, timeout time.Duration) (*ModelTestRun, error) {
	modelTestMu.Lock()
	defer modelTestMu.Unlock()
	if modelTestActive {
		return nil, fmt.Errorf("another modeltest run is already active")
	}
	modelTestActive = true
	runCtx, cancel := context.WithCancel(context.Background())
	if hasLocalEgress(requestCtx) {
		runCtx = withLocalEgress(runCtx)
	}
	run := &ModelTestRun{
		ID:        randID("mtest"),
		Suite:     suite,
		Models:    append([]string(nil), models...),
		Status:    "running",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		prompts:   append([]ModelTestPrompt(nil), prompts...),
		timeout:   timeout,
		subs:      map[chan string]struct{}{},
		cancel:    cancel,
	}
	if len(modelTestOrder) >= 10 {
		oldest := modelTestOrder[0]
		modelTestOrder = modelTestOrder[1:]
		delete(modelTestRuns, oldest)
	}
	modelTestRuns[run.ID] = run
	modelTestOrder = append(modelTestOrder, run.ID)
	b.goSafe("modeltest-"+run.ID, func() {
		b.executeModelTestRun(runCtx, run, prompts, timeout)
	}, GoSafeOptions{OnPanic: func(recovered any) {
		modelTestMu.Lock()
		run.Status = "failed"
		run.Error = fmt.Sprintf("internal error: %v", recovered)
		modelTestMu.Unlock()
		event, _ := json.Marshal(map[string]any{"event": "failed", "error": run.Error})
		b.publishModelTestEvent(run, string(event))
	}})
	return run, nil
}

func (b *Bridge) publishModelTestEvent(run *ModelTestRun, ev string) {
	modelTestMu.Lock()
	for ch := range run.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	modelTestMu.Unlock()
}

func (b *Bridge) executeModelTestRun(ctx context.Context, run *ModelTestRun, prompts []ModelTestPrompt, perTimeout time.Duration) {
	defer func() {
		modelTestMu.Lock()
		if run.Status == "running" {
			run.Status = "completed"
		}
		run.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		run.Current = ""
		modelTestActive = false
		for ch := range run.subs {
			close(ch)
		}
		run.subs = map[chan string]struct{}{}
		modelTestMu.Unlock()
	}()

	for _, model := range run.Models {
		if ctx.Err() != nil {
			return
		}
		modelTestMu.Lock()
		run.Current = model
		modelTestMu.Unlock()
		b.publishModelTestEvent(run, fmt.Sprintf(`{"event":"model_start","model":%q}`, model))

		for _, p := range prompts {
			if ctx.Err() != nil {
				return
			}
			pCtx, pCancel := context.WithTimeout(ctx, perTimeout)
			t0 := time.Now()
			body, _ := json.Marshal(map[string]any{
				"model":      model,
				"messages":   []map[string]string{{"role": "user", "content": p.Prompt}},
				"max_tokens": 256,
				"stream":     false,
			})
			req := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(pCtx)
			carryLocalEgress(pCtx, req)
			req.Header.Set("Content-Type", "application/json")
			if b.cfg.BridgeToken != "" {
				req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
			}
			rec := httptest.NewRecorder()
			b.ServeHTTP(rec, req)
			pCancel()
			elapsed := time.Since(t0)

			res := ModelTestResult{
				Model:      model,
				PromptName: p.Name,
				Status:     rec.Code,
				LatencyMS:  elapsed.Milliseconds(),
			}
			var parsed map[string]any
			if json.Unmarshal(rec.Body.Bytes(), &parsed) == nil {
				if usage, ok := parsed["usage"].(map[string]any); ok {
					res.CompletionTokens = int64FromAny(usage["completion_tokens"])
				}
				if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
					if c0, ok := choices[0].(map[string]any); ok {
						if msg, ok := c0["message"].(map[string]any); ok {
							txt, _ := msg["content"].(string)
							if len(txt) > 180 {
								res.Excerpt = txt[:180] + "..."
							} else {
								res.Excerpt = txt
							}
							if p.Expect == "" {
								res.Passed = rec.Code == 200 && strings.TrimSpace(txt) != ""
							} else if re, rErr := regexp.Compile(p.Expect); rErr == nil {
								res.Passed = rec.Code == 200 && re.MatchString(txt)
							}
						}
					}
				}
				if errObj, ok := parsed["error"].(map[string]any); ok {
					res.Error, _ = errObj["message"].(string)
				}
			}
			if res.CompletionTokens > 0 && elapsed.Seconds() > 0 {
				res.TokensPerSec = float64(res.CompletionTokens) / elapsed.Seconds()
			}

			modelTestMu.Lock()
			run.Results = append(run.Results, res)
			modelTestMu.Unlock()
			evBytes, _ := json.Marshal(res)
			b.publishModelTestEvent(run, string(evBytes))
		}

		// Always unload NPU model between sequential models to keep RAM/NPU clean.
		if !strings.HasPrefix(model, "hf.co/") {
			if base := b.activeDeviceURL(); base != nil {
				_, _, _ = b.callDevice(context.Background(), base, http.MethodPost, "/api/v1/models/"+model+"/stop", base.Host, []byte(`{}`))
			}
		}
	}
}

func (b *Bridge) streamModelTestEvents(w http.ResponseWriter, r *http.Request, run *ModelTestRun) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "streaming_unsupported", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := make(chan string, 16)
	modelTestMu.Lock()
	if run.Status != "running" {
		modelTestMu.Unlock()
		raw, _ := json.Marshal(snapshotModelTestRun(run))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
		return
	}
	run.subs[ch] = struct{}{}
	modelTestMu.Unlock()

	for {
		select {
		case <-r.Context().Done():
			modelTestMu.Lock()
			delete(run.subs, ch)
			modelTestMu.Unlock()
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		}
	}
}

func formatModelTestMarkdown(run *ModelTestRun) string {
	snapshot := snapshotModelTestRun(run)
	var sb strings.Builder
	sb.WriteString(formatModelLeaderboardMarkdown(&snapshot))
	fmt.Fprintf(&sb, "Suite: `%s` · Status: `%s`\n\n", snapshot.Suite, snapshot.Status)
	sb.WriteString("\n## Prompt details\n\n")
	sb.WriteString("| Model | Prompt | Status | Latency (ms) | tok/s | Passed |\n")
	sb.WriteString("|---|---|---:|---:|---:|:---:|\n")
	for _, r := range snapshot.Results {
		pass := "❌"
		if r.Passed {
			pass = "✅"
		}
		sb.WriteString(fmt.Sprintf("| %s | %s | %d | %d | %.1f | %s |\n", r.Model, r.PromptName, r.Status, r.LatencyMS, r.TokensPerSec, pass))
	}
	return sb.String()
}

// cancelModelTestRun stops a running run. A finished run keeps the status it
// ended with: a late DELETE answers 409, like a deny of a finished agent job.
func cancelModelTestRun(w http.ResponseWriter, run *ModelTestRun) {
	modelTestMu.Lock()
	running := run.Status == "running"
	if running {
		if run.cancel != nil {
			run.cancel()
		}
		run.Status = "canceled"
	}
	modelTestMu.Unlock()
	if !running {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "modeltest_finished", "the modeltest run has already finished")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run_id": run.ID, "status": "canceled"})
}
