package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// The Tiiny's Ollama (inside OpenWebUI) runs hf.co/ models on the CPU and
// keeps them in RAM for a while after use. These routes show which models
// are loaded and load or unload one on purpose, so an agent can warm a model
// before a chat instead of running into the header timeout. All of them go
// through the OpenWebUI backend with its session, never the device token.

// defaultHFKeepAlive keeps a loaded model in RAM when the caller names none.
const defaultHFKeepAlive = "30m"

// maxOllamaStateReplyBytes bounds a reply of /api/ps or /api/generate.
const maxOllamaStateReplyBytes = 256 << 10

// hfKeepAlivePattern accepts a Go duration such as "30m" or "1h30m", "-1"
// (until unloaded) or a number of seconds; ollamaKeepAlive rewrites the last
// two for Ollama.
var hfKeepAlivePattern = regexp.MustCompile(`^(-1|\d+(\.\d+)?(ns|us|ms|s|m|h)?((\d+(\.\d+)?)(ns|us|ms|s|m|h))*)$`)

// hfMemoryPattern finds Ollama's "requires more system memory (X) than is
// available (Y)" in an error.
var hfMemoryPattern = regexp.MustCompile(`requires more system memory \(([^)]+)\) than is available \(([^)]+)\)`)

type ollamaLoadRequest struct {
	Model     string `json:"model"`
	KeepAlive any    `json:"keep_alive"`
	All       bool   `json:"all"`
}

func (b *Bridge) handleRouterHFOllamaPS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET")
		return
	}
	status, raw, err := b.ollamaStateCall(r.Context(), http.MethodGet, "/ollama/api/ps", nil)
	if err != nil {
		writeHFStateError(w, err)
		return
	}
	if status >= http.StatusBadRequest {
		writeOpenAIError(w, status, "server_error", "ollama_error", "Ollama /api/ps failed: "+upstreamErrorDetail(raw))
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(raw))
}

func (b *Bridge) handleRouterHFOllamaLoad(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeOllamaLoadRequest(w, r, false)
	if !ok {
		return
	}
	keepAlive := ollamaKeepAlive(payload.KeepAlive)
	ctx, cancel := context.WithTimeout(r.Context(), b.hfTimeout())
	defer cancel()
	raw, ok := b.ollamaGenerateState(ctx, w, payload.Model, keepAlive)
	if !ok {
		return
	}
	var reply struct {
		LoadDuration int64  `json:"load_duration"`
		Freed        string `json:"tiiny_freed"`
	}
	_ = json.Unmarshal(raw, &reply)
	out := map[string]any{"ok": true, "loaded": true, "model": payload.Model,
		"keep_alive": keepAlive, "load_duration_ms": reply.LoadDuration / 1e6}
	if reply.Freed != "" {
		out["freed"] = reply.Freed
		w.Header().Set(hfFreedHeader, reply.Freed)
	}
	writeJSON(w, http.StatusOK, out)
}

func (b *Bridge) handleRouterHFOllamaUnload(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeOllamaLoadRequest(w, r, true)
	if !ok {
		return
	}
	if payload.All {
		b.unloadAllOllamaModels(w, r)
		return
	}
	if _, ok := b.ollamaGenerateState(r.Context(), w, payload.Model, 0); ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unloaded": true, "model": payload.Model})
	}
}

// ollamaGenerateState sends Ollama an empty generate for model, which only
// loads it (or with keep_alive 0 unloads it). On failure it has answered w.
func (b *Bridge) ollamaGenerateState(ctx context.Context, w http.ResponseWriter, model string, keepAlive any) ([]byte, bool) {
	body, _ := json.Marshal(map[string]any{"model": model, "prompt": "", "keep_alive": keepAlive, "stream": false})
	status, raw, err := b.ollamaStateCall(ctx, http.MethodPost, "/ollama/api/generate", body)
	if err != nil {
		writeHFStateError(w, err)
		return nil, false
	}
	if status >= http.StatusBadRequest {
		problem, known := hfUpstreamProblem(model, status, raw)
		if !known {
			problem = hfProblem{status, "server_error", "ollama_error", "Ollama could not load or unload " + model + ": " + upstreamErrorDetail(raw)}
		}
		problem.writeOpenAI(w)
		return nil, false
	}
	return raw, true
}

// ollamaStateCall sends one request to the OpenWebUI Ollama proxy, starting
// OpenWebUI and signing in first. Its errors are classified like a chat's.
func (b *Bridge) ollamaStateCall(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	if _, err := b.openWebUISessionToken(ctx); err != nil {
		return 0, nil, err
	}
	req := newInternalRequest(method, path, nil).WithContext(ctx)
	resp, err := b.openWebUIRequest(req, method, path, body)
	if err != nil {
		return 0, nil, openWebUITransportError("openwebui", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOllamaStateReplyBytes))
	if err != nil {
		return 0, nil, openWebUITransportError("openwebui", err)
	}
	return resp.StatusCode, raw, nil
}

func writeHFStateError(w http.ResponseWriter, err error) {
	if writeHFSendError(w, err) {
		return
	}
	var statusErr *upstreamStatusError
	if errors.As(err, &statusErr) {
		writeOpenAIError(w, statusErr.status, "server_error", "openwebui_unavailable", statusErr.message)
		return
	}
	writeOpenAIError(w, http.StatusBadGateway, "server_error", "openwebui_unreachable", err.Error())
}

func decodeOllamaLoadRequest(w http.ResponseWriter, r *http.Request, allowAll bool) (ollamaLoadRequest, bool) {
	var payload ollamaLoadRequest
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "POST")
		return payload, false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err == nil {
		err = json.Unmarshal(raw, &payload)
	}
	if err == nil && allowAll && payload.All {
		return payload, true
	}
	if err != nil || strings.TrimSpace(payload.Model) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", `A JSON body with "model" is required`)
		return payload, false
	}
	model, err := normalizeOllamaHFModel(ollamaModelRequest{Model: payload.Model})
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_model",
			"model must be an Ollama model or hf.co/owner/repository reference")
		return payload, false
	}
	payload.Model = model
	if !validHFKeepAlive(payload.KeepAlive) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_keep_alive",
			`keep_alive must be a duration such as "30m" or "2h", -1 (keep loaded) or a number of seconds`)
		return payload, false
	}
	return payload, true
}

func validHFKeepAlive(value any) bool {
	switch v := value.(type) {
	case nil, float64:
		return true
	case string:
		return hfKeepAlivePattern.MatchString(strings.TrimSpace(v))
	}
	return false
}

// ollamaKeepAlive is a valid keep_alive in the form Ollama reads. Ollama
// parses a string as a Go duration, which needs a unit, so it refuses "-1" and
// "30": they become the number -1 and "30s".
func ollamaKeepAlive(value any) any {
	if value == nil {
		return defaultHFKeepAlive
	}
	text, isText := value.(string)
	if !isText {
		return value
	}
	text = strings.TrimSpace(text)
	if text == "-1" {
		return -1
	}
	if _, err := strconv.ParseFloat(text, 64); err == nil {
		return text + "s"
	}
	return text
}

// hfMemoryProblem is the clear error for a model that does not fit in the
// free RAM of the Tiiny, with Ollama's numbers.
func hfMemoryProblem(model, detail string) (hfProblem, bool) {
	match := hfMemoryPattern.FindStringSubmatch(detail)
	if match == nil {
		return hfProblem{}, false
	}
	return hfProblem{http.StatusInsufficientStorage, "server_error", "model_too_large_for_memory", fmt.Sprintf(
		"Model %q needs %s of RAM, but only %s is free on the Tiiny (about 33 GB in total, shared with the NPU models; "+
			"hf.co/ models run on the CPU). Free memory first: unload other hf.co/ models with POST /router/hf/ollama/unload "+
			"(MCP tiiny_hf_unload; see GET /router/hf/ollama/ps), stop an NPU model with tiiny_model_control, "+
			"or pull a smaller quantization. Ollama said: %s", model, match[1], match[2], detail)}, true
}

// unloadAllOllamaModels frees the RAM of every loaded Ollama model (the
// WebUI's "Free memory").
func (b *Bridge) unloadAllOllamaModels(w http.ResponseWriter, r *http.Request) {
	loaded, err := b.ollamaLoadedModels(r.Context())
	if err != nil {
		writeHFStateError(w, err)
		return
	}
	unloaded, failed := []string{}, []string{}
	var freed int64
	for _, model := range loaded {
		if err := b.unloadOllamaModel(r.Context(), model.id()); err != nil {
			failed = append(failed, model.id()+": "+err.Error())
			continue
		}
		unloaded = append(unloaded, model.id())
		freed += model.Size
	}
	recordAudit(r, "hf_unload_all", "ok", strings.Join(unloaded, ", "))
	writeJSON(w, http.StatusOK, map[string]any{"ok": len(failed) == 0, "unloaded": unloaded, "failed": failed,
		"freed_bytes": freed, "freed": formatGiB(freed)})
}
