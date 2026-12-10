package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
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
		logEvent("warn", "openwebui_models", "hf.co/ models are left out of the model list", map[string]any{"err": err.Error()})
		return nil, err
	}
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		out = append(out, map[string]any{"id": name, "object": "model", "owned_by": "ollama"})
	}
	return out, nil
}

// ollamaModelNames reads the model names of /ollama/api/tags.
func (b *Bridge) ollamaModelNames(r *http.Request) ([]string, error) {
	resp, err := b.openWebUIRequest(r, http.MethodGet, "/ollama/api/tags", nil)
	if err != nil {
		return nil, openWebUIListError(err)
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
	problem, ok := openWebUISendProblem(classifyOpenWebUIError(err))
	if !ok {
		return err
	}
	return fmt.Errorf("%s: %s", problem.code, strings.ReplaceAll(problem.message, "\n", " "))
}
