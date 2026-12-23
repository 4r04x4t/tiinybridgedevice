package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// openWebUIListErrorHeader says on GET /v1/models why the hf.co/ models of
// the OpenWebUI backend are missing from the list.
const openWebUIListErrorHeader = "X-Tiiny-OpenWebUI-Error"

// ollamaListedModels lists the models of the OpenWebUI backend's Ollama
// (the pulled hf.co/ models) as /v1/models entries. The error says, on one
// line, why the list could not be read.
func (b *Bridge) ollamaListedModels(r *http.Request) ([]map[string]any, error) {
	names, err := b.ollamaModelNames(r)
	if err != nil {
		err = openWebUIListError(err)
		logEvent("warn", "openwebui_models", "hf.co/ models are left out of the model list", map[string]any{"err": err.Error()})
		return nil, err
	}
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		out = append(out, map[string]any{"id": name, "object": "model", "owned_by": "ollama"})
	}
	return out, nil
}

// ollamaModelNames reads the model names of /ollama/api/tags. A backend that
// could not be reached or signed in to is an error openWebUISendProblem knows.
func (b *Bridge) ollamaModelNames(r *http.Request) ([]string, error) {
	resp, err := b.openWebUIRequest(r, http.MethodGet, "/ollama/api/tags", nil)
	if err != nil {
		return nil, classifyOpenWebUIError(err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	_ = resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("http_%d: the OpenWebUI backend answered: %s", resp.StatusCode, upstreamErrorDetail(raw))
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &tags); err != nil {
		return nil, fmt.Errorf("invalid_reply: the OpenWebUI backend sent an unreadable model list")
	}
	names := make([]string, 0, len(tags.Models))
	for _, model := range tags.Models {
		if model.Name != "" {
			names = append(names, model.Name)
		}
	}
	return names, nil
}

// openWebUIListError is the one-line "code: message" of a failed listing.
func openWebUIListError(err error) error {
	problem, ok := openWebUISendProblem(err)
	if !ok {
		return err
	}
	return fmt.Errorf("%s: %s", problem.code, strings.ReplaceAll(problem.message, "\n", " "))
}

// writeHFModelLookup answers GET /v1/models/{id} for an hf.co/ model from
// the OpenWebUI backend's Ollama, which the Tiiny runtime's list lacks.
func (b *Bridge) writeHFModelLookup(w http.ResponseWriter, r *http.Request, modelID string) {
	names, err := b.ollamaModelNames(r)
	if err != nil {
		if !b.writeHFSendFailure(w, err) {
			writeOpenAIError(w, http.StatusBadGateway, "server_error", "upstream_error", err.Error())
		}
		return
	}
	for _, name := range names {
		if name == modelID {
			writeJSON(w, http.StatusOK, map[string]any{"id": name, "object": "model", "owned_by": "ollama"})
			return
		}
	}
	hfNotPulledProblem(modelID, "").writeOpenAI(w)
}

// handoffHFResponses serves a passthrough-mode POST /v1/responses for an
// hf.co/ model through the Responses-to-chat translator, as translate mode
// does: OpenWebUI's Ollama speaks only chat completions. The translator
// takes its own inference slot, so the proxy's is given back first.
func (b *Bridge) handoffHFResponses(w http.ResponseWriter, r *http.Request, raw []byte, model string) bool {
	if r.URL.Path != "/v1/responses" {
		return false
	}
	if _, _, authKind := b.resolveInferenceTarget(model, r.URL.Path); authKind != "openwebui" {
		return false
	}
	releaseRequestInferenceSlot(r.Context())
	r.Body = io.NopCloser(bytes.NewReader(raw))
	b.handleResponsesViaChat(w, r, time.Now())
	return true
}

// routeHFCompletion sends a legacy POST /v1/completions for an hf.co/
// model to the OpenWebUI backend's Ollama, signed like a chat. Only the
// target changes: native completions keep the plain proxy path.
func (b *Bridge) routeHFCompletion(r *http.Request, pipeline *proxyPipeline) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/completions" {
		return false
	}
	var request struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(pipeline.rawRequest, &request) != nil {
		return false
	}
	target, host, auth := b.resolveInferenceTarget(request.Model, r.URL.Path)
	if target == "" {
		return false
	}
	pipeline.localModel = request.Model
	pipeline.targetURL, pipeline.hostHeader, pipeline.authKind = target, host, auth
	return true
}

// ollamaNativeInferencePaths are Ollama's own inference endpoints, reached
// as /ollama/api/... or, on the ollama.* host, as /api/...
var ollamaNativeInferencePaths = []string{"/api/chat", "/api/generate"}

// inferenceRoutePath is the upstream path of route for a request to
// reqPath, or "" when the route does not serve that request. Chat and
// Responses requests use the route's chat path; legacy completions and
// Ollama's own API keep their path under OpenWebUI's /ollama prefix.
func inferenceRoutePath(route inferencePrefixRoute, reqPath string) string {
	if strings.Contains(reqPath, "chat/completions") || strings.Contains(reqPath, "/responses") {
		return route.path
	}
	if reqPath == "/v1/completions" {
		return "/ollama/v1/completions"
	}
	for _, native := range ollamaNativeInferencePaths {
		if reqPath == native || reqPath == "/ollama"+native {
			return "/ollama" + native
		}
	}
	return ""
}
