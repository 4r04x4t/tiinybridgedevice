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
	out := &mcpPullWriter{header: http.Header{}}
	b.ServeHTTP(out, b.mcpInternalRequest(ctx, http.MethodPost, "/router/hf/ollama/pull", body))
	return out.result()
}

// mcpPullWriter receives the reply of an in-process pull. It is not a
// recorder, because that would hold the whole progress log in RAM.
type mcpPullWriter struct {
	hfPullProgress
	header http.Header
	code   int
}

func (w *mcpPullWriter) Header() http.Header { return w.header }
func (w *mcpPullWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
}

// result is the tool result once the route has returned: the preflight note,
// then the refusal, the failed line or the last status.
func (w *mcpPullWriter) result() map[string]any {
	w.endLine()
	lines := []string{}
	for _, line := range [][]byte{w.note, w.last} {
		if len(line) > 0 {
			lines = append(lines, string(line))
		}
	}
	if !w.succeeded() && !w.failed {
		lines = append(lines, "The pull ended before the download was complete.")
	}
	return mcpTextResult(strings.Join(lines, "\n"), !w.succeeded() || w.code >= http.StatusBadRequest)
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
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, b.mcpInternalRequest(ctx, method, path, body))
	return mcpTextResult(rec.Body.String(), rec.Code >= 400)
}

func (b *Bridge) mcpInternalRequest(ctx context.Context, method, path string, body any) *http.Request {
	raw, _ := json.Marshal(body)
	req := newInternalRequest(method, path, bytes.NewReader(raw)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	return req
}

// executeMCPHFPS lists the hf.co models loaded in the Tiiny's Ollama through
// GET /router/hf/ollama/ps.
func (b *Bridge) executeMCPHFPS(ctx context.Context, _ map[string]any) map[string]any {
	return b.mcpInternalRoute(ctx, http.MethodGet, "/router/hf/ollama/ps", map[string]any{})
}

// executeMCPHFLoad loads an hf.co model into RAM through
// POST /router/hf/ollama/load.
func (b *Bridge) executeMCPHFLoad(ctx context.Context, args map[string]any) map[string]any {
	model, _ := args["model"].(string)
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("Missing required argument: model", true)
	}
	body := map[string]any{"model": strings.TrimSpace(model)}
	if keepAlive, ok := args["keep_alive"]; ok {
		body["keep_alive"] = keepAlive
	}
	return b.mcpInternalRoute(ctx, http.MethodPost, "/router/hf/ollama/load", body)
}

// executeMCPHFUnload frees an hf.co model's RAM through
// POST /router/hf/ollama/unload.
func (b *Bridge) executeMCPHFUnload(ctx context.Context, args map[string]any) map[string]any {
	if all, _ := args["all"].(bool); all {
		return b.mcpInternalRoute(ctx, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"all": true})
	}
	model, _ := args["model"].(string)
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("Missing required argument: model", true)
	}
	return b.mcpInternalRoute(ctx, http.MethodPost, "/router/hf/ollama/unload", map[string]any{"model": strings.TrimSpace(model)})
}
