package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
)

// executeMCPHFPull pulls an hf.co model through POST /router/hf/ollama/pull,
// so the route's checks, limits and audit apply unchanged.
func (b *Bridge) executeMCPHFPull(ctx context.Context, args map[string]any) map[string]any {
	model, _ := args["model"].(string)
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("Missing required argument: model", true)
	}
	body := map[string]any{"model": strings.TrimSpace(model)}
	if skip, _ := args["skip_preflight"].(bool); skip {
		body["skip_preflight"] = true
	}
	return b.mcpInternalRoute(ctx, http.MethodPost, "/router/hf/ollama/pull", body)
}

// executeMCPHFDelete deletes a pulled hf.co model through
// DELETE /router/hf/ollama/delete.
func (b *Bridge) executeMCPHFDelete(ctx context.Context, args map[string]any) map[string]any {
	model, _ := args["model"].(string)
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("Missing required argument: model", true)
	}
	return b.mcpInternalRoute(ctx, http.MethodDelete, "/router/hf/ollama/delete", map[string]any{"model": strings.TrimSpace(model)})
}

// mcpInternalRoute serves an admin route in-process with the admin token;
// the MCP admin gate has already run for the caller.
func (b *Bridge) mcpInternalRoute(ctx context.Context, method, path string, body any) map[string]any {
	raw, _ := json.Marshal(body)
	req := newInternalRequest(method, path, bytes.NewReader(raw)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	return mcpTextResult(rec.Body.String(), rec.Code >= 400)
}
