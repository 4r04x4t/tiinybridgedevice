package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
)

// hfToolError is the clear text of an hf.co/ backend failure for an MCP tool
// result or a chat reply: the error code, then the same message the HTTP
// routes give.
type hfToolError struct{ problem hfProblem }

func (e *hfToolError) Error() string { return e.problem.code + ": " + e.problem.message }

// mcpModelChat sends an OpenAI chat body for model, as tiiny_chat and the
// local_* tools do. An hf.co/ model is served by the OpenWebUI backend: it
// is signed with the OpenWebUI session (never the device token) and is not
// started on the native runtime. Other models go to the Tiiny runtime,
// started first. The reply is the status and body, as tgCallTiinyLimit gives.
func (b *Bridge) mcpModelChat(ctx context.Context, model string, body []byte) (int, []byte, error) {
	target, host, authKind := b.resolveInferenceTarget(model, "/v1/chat/completions")
	if authKind != "openwebui" {
		b.ensureModelRunning(ctx, model)
		return b.tgCallTiinyLimit(ctx, http.MethodPost, "/v1/chat/completions", "", b.openaiURL.Host, body, tgMaxChatReplyBytes)
	}
	resp, err := b.sendOpenWebUIChat(ctx, target, host, body)
	if err != nil {
		if problem, ok := openWebUISendProblem(err); ok {
			return 0, nil, &hfToolError{problem}
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, tgMaxChatReplyBytes))
	if err != nil {
		return 0, nil, err
	}
	if problem, ok := hfUpstreamProblem(model, resp.StatusCode, raw); ok && resp.StatusCode >= http.StatusBadRequest {
		return 0, nil, &hfToolError{problem}
	}
	return resp.StatusCode, raw, nil
}

// mcpChatErrorText is the tool text for a failed mcpModelChat: the clear
// hf.co/ message as it is, anything else after prefix.
func mcpChatErrorText(prefix string, err error) string {
	var toolErr *hfToolError
	if errors.As(err, &toolErr) {
		return toolErr.Error()
	}
	return prefix + err.Error()
}

// unifiedModelsResult is GET /v1/models, served in-process, as a tool
// result. When the hf.co/ models are missing, a second item says why.
func (b *Bridge) unifiedModelsResult(ctx context.Context) map[string]any {
	rec := httptest.NewRecorder()
	b.handleUnifiedModels(rec, newInternalRequest(http.MethodGet, "/v1/models", nil).WithContext(ctx))
	result := mcpTextResult(rec.Body.String(), false)
	if reason := rec.Header().Get(openWebUIListErrorHeader); reason != "" {
		result["content"] = append(result["content"].([]map[string]any), map[string]any{
			"type": "text", "text": "hf.co/ models are missing from this list: " + reason,
		})
	}
	return result
}
