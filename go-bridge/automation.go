package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

type PromptPreset struct {
	Name         string  `json:"name"`
	Model        string  `json:"model,omitempty"`
	SystemPrompt string  `json:"system_prompt,omitempty"`
	Temperature  float64 `json:"temperature,omitempty"`
	MaxTokens    int     `json:"max_tokens,omitempty"`
}

type WebhookSub struct {
	ID     string   `json:"id"`
	URL    string   `json:"url"`
	Events []string `json:"events,omitempty"`
}

type BatchJob struct {
	ID         string           `json:"batch_id"`
	Status     string           `json:"status"`
	Total      int              `json:"total"`
	Completed  int              `json:"completed"`
	CreatedAt  string           `json:"created_at"`
	FinishedAt string           `json:"finished_at,omitempty"`
	Error      string           `json:"error,omitempty"`
	Results    []map[string]any `json:"results"`
}

var (
	presetsMu   sync.Mutex
	presetStore = builtinPresets()

	webhooksMu   sync.Mutex
	webhookStore = map[string]WebhookSub{}

	batchMu    sync.Mutex
	batchJobs  = map[string]*BatchJob{}
	batchOrder []string
)

func (b *Bridge) handleRouterPresets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		presetsMu.Lock()
		out := make([]PromptPreset, 0, len(presetStore))
		for _, p := range presetStore {
			out = append(out, p)
		}
		presetsMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"presets": out})
	case http.MethodPost:
		var p PromptPreset
		if err := json.NewDecoder(io.LimitReader(r.Body, maxPresetBytes)).Decode(&p); err != nil || strings.TrimSpace(p.Name) == "" {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "preset_name_required", "preset name is required")
			return
		}
		p.Name = strings.TrimSpace(p.Name)
		err := commitAutomationChange(&presetsMu, &presetStore, presetsFile, func(store map[string]PromptPreset) error {
			if len(store) >= maxPresets {
				return errPresetLimit
			}
			store[p.Name] = p
			return nil
		})
		if err != nil {
			writePresetSaveError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	case http.MethodDelete:
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		_ = commitAutomationChange(&presetsMu, &presetStore, presetsFile, func(store map[string]PromptPreset) error {
			if _, ok := store[name]; !ok {
				return errAutomationNoChange
			}
			delete(store, name)
			return nil
		})
		writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
	default:
		writeMethodNotAllowed(w, "GET, POST, DELETE")
	}
}

func writePresetSaveError(w http.ResponseWriter, err error) {
	if errors.Is(err, errPresetLimit) {
		writeOpenAIError(w, http.StatusInsufficientStorage, "invalid_request_error", "preset_limit", "preset limit (32) reached")
		return
	}
	writeOpenAIError(w, http.StatusInsufficientStorage, "invalid_request_error", "preset_storage_full", "preset does not fit the saved preset storage (32 KiB per preset, 128 KiB in all); shorten or delete presets")
}

func (b *Bridge) handleRouterWebhooks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		webhooksMu.Lock()
		out := make([]WebhookSub, 0, len(webhookStore))
		for _, s := range webhookStore {
			s.URL = redactURLUserInfo(s.URL)
			out = append(out, s)
		}
		webhooksMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
	case http.MethodPost:
		var req WebhookSub
		err := json.NewDecoder(io.LimitReader(r.Body, maxWebhookBytes)).Decode(&req)
		req.URL = strings.TrimSpace(req.URL)
		if err != nil || req.URL == "" {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "webhook_url_required", "webhook url is required")
			return
		}
		if _, err := validatePublicFetchURL(req.URL, b.cfg.AllowPrivateURLs); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "ssrf_blocked", err.Error())
			return
		}
		if req.ID == "" {
			req.ID = randID("wh")
		}
		err = commitAutomationChange(&webhooksMu, &webhookStore, webhooksFile, func(store map[string]WebhookSub) error {
			if len(store) >= maxWebhooks {
				return errWebhookLimit
			}
			store[req.ID] = req
			return nil
		})
		if err != nil {
			writeWebhookSaveError(w, err)
			return
		}
		recordAudit(r, "webhook_add", "ok", req.ID)
		writeJSON(w, http.StatusOK, req)
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		_ = commitAutomationChange(&webhooksMu, &webhookStore, webhooksFile, func(store map[string]WebhookSub) error {
			if _, ok := store[id]; !ok {
				return errAutomationNoChange
			}
			delete(store, id)
			return nil
		})
		writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
	default:
		writeMethodNotAllowed(w, "GET, POST, DELETE")
	}
}

// redactURLUserInfo hides the user-info part of a webhook URL (a password or a
// token used as user name) in replies; the store keeps the full URL for
// delivery. A URL without user info is returned unchanged apart from surrounding
// spaces, which a URL stored by an older build may still have.
func redactURLUserInfo(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return "[unparsable url]"
	}
	if u.User == nil {
		return raw
	}
	u.User = url.User("xxxxx")
	return u.String()
}

func writeWebhookSaveError(w http.ResponseWriter, err error) {
	if errors.Is(err, errWebhookLimit) {
		writeOpenAIError(w, http.StatusInsufficientStorage, "invalid_request_error", "webhook_limit", "webhook limit (16) reached")
		return
	}
	writeOpenAIError(w, http.StatusInsufficientStorage, "invalid_request_error", "webhook_storage_full", "webhook does not fit the saved webhook storage (16 KiB per webhook, 64 KiB in all); shorten or delete webhooks")
}

func (b *Bridge) fireWebhookEvent(event string, payload map[string]any) {
	webhooksMu.Lock()
	var targets []string
	for _, s := range webhookStore {
		if len(s.Events) == 0 {
			targets = append(targets, s.URL)
			continue
		}
		for _, ev := range s.Events {
			if ev == event || ev == "*" {
				targets = append(targets, s.URL)
				break
			}
		}
	}
	webhooksMu.Unlock()
	if len(targets) == 0 {
		return
	}
	body, _ := json.Marshal(map[string]any{"event": event, "ts": time.Now().UTC().Format(time.RFC3339), "payload": payload})
	for _, u := range targets {
		targetURL := u
		b.goSafe("webhook-delivery", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := newSafePublicHTTPClient(5*time.Second, b.cfg.AllowPrivateURLs).Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		})
	}
}

// Limits of one POST /v1/batch.
const (
	maxBatchBodyBytes = 512 * 1024
	maxBatchItems     = 50
)

// parseBatchItems splits a JSONL batch into its items, one JSON object per
// non-empty line. A batch that cannot run as sent is refused: a dropped item
// would look like a finished one and shift the index of the later results.
// The items stay raw text, which takes far less memory than decoded maps.
func parseBatchItems(raw []byte) ([]json.RawMessage, error) {
	var items []json.RawMessage
	for number := 1; len(raw) > 0; number++ {
		line, rest, _ := bytes.Cut(raw, []byte("\n"))
		raw = rest
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		if line[0] != '{' || !json.Valid(line) {
			return nil, fmt.Errorf("line %d is not a JSON object", number)
		}
		if len(items) == maxBatchItems {
			return nil, fmt.Errorf("a batch may hold at most %d items", maxBatchItems)
		}
		items = append(items, json.RawMessage(line))
	}
	if len(items) == 0 {
		return nil, errors.New("empty batch body")
	}
	return items, nil
}

func (b *Bridge) handleBatchAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/batch" {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, "POST")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBatchBodyBytes))
		if err != nil {
			writeBodyReadError(w, err)
			return
		}
		items, err := parseBatchItems(raw)
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_batch", err.Error())
			return
		}
		job := &BatchJob{
			ID:        randID("batch"),
			Status:    "running",
			Total:     len(items),
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		accepted := *job // copied before the batch goroutine can touch it
		batchMu.Lock()
		if len(batchOrder) >= 10 {
			oldest := batchOrder[0]
			batchOrder = batchOrder[1:]
			delete(batchJobs, oldest)
		}
		batchJobs[job.ID] = job
		batchOrder = append(batchOrder, job.ID)
		batchMu.Unlock()

		// Items run under the caller's own credential, client name and egress
		// limit, so its quota, scope, route and usage accounting apply to every
		// item; they must never be replayed with the admin token.
		caller := callerIdentityHeaders(r)
		b.goSafe("batch-"+job.ID, func() {
			for i, item := range items {
				req := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(item))
				req.Header = caller.Clone() // serving a request may change its headers
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				b.ServeHTTP(rec, req)
				var respObj any
				if json.Unmarshal(rec.Body.Bytes(), &respObj) != nil {
					respObj = rec.Body.String()
				}
				batchMu.Lock()
				job.Results = append(job.Results, map[string]any{"index": i, "status": rec.Code, "response": respObj})
				job.Completed = i + 1
				batchMu.Unlock()
			}
			batchMu.Lock()
			job.Status = "completed"
			job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			batchMu.Unlock()
			b.fireWebhookEvent("batch.completed", map[string]any{"batch_id": job.ID, "total": job.Total})
		}, GoSafeOptions{OnPanic: func(recovered any) {
			batchMu.Lock()
			job.Status = "failed"
			job.Error = fmt.Sprintf("internal error: %v", recovered)
			job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			batchMu.Unlock()
		}})
		writeJSON(w, http.StatusAccepted, accepted)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/v1/batch/")
	batchMu.Lock()
	job, ok := batchJobs[id]
	var cp BatchJob
	if ok {
		cp = *job
		cp.Results = append([]map[string]any(nil), job.Results...)
	}
	batchMu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "batch not found", "type": "invalid_request_error", "code": "not_found"}})
		return
	}
	if r.URL.Query().Get("format") == "jsonl" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, res := range cp.Results {
			b, _ := json.Marshal(res)
			_, _ = w.Write(append(b, '\n'))
		}
		return
	}
	writeJSON(w, http.StatusOK, cp)
}
