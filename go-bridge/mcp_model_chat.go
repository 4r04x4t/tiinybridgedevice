package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// hfToolError is the clear text of an hf.co/ backend failure for an MCP tool
// result or a chat reply: the error code, then the same message the HTTP
// routes give.
type hfToolError struct{ problem hfProblem }

func (e *hfToolError) Error() string { return e.problem.code + ": " + e.problem.message }

// mcpModelChat sends an OpenAI chat body for model, as tiiny_chat, the
// local_* tools and detached Telegram jobs do. The caller holds the inference
// slot. An hf.co/ model is served by the OpenWebUI backend: it is signed with
// the OpenWebUI session (never the device token) and is not started on the
// native runtime. Other models go to the Tiiny runtime, started first. The
// reply is the status and body, as tgCallTiinyLimit gives.
func (b *Bridge) mcpModelChat(ctx context.Context, model string, body []byte) (int, []byte, error) {
	target, host, authKind := b.resolveInferenceTarget(model, "/v1/chat/completions")
	if authKind != "openwebui" {
		b.ensureModelRunning(ctx, model)
		return b.tgCallTiinyLimit(ctx, http.MethodPost, "/v1/chat/completions", "", b.openaiURL.Host, body, tgMaxChatReplyBytes)
	}
	ctx, cancel := context.WithTimeout(ctx, b.hfTimeout())
	defer cancel()
	resp, err := b.sendOpenWebUIChat(ctx, target, host, streamedChatBody(body))
	if err != nil {
		if problem, ok := openWebUISendProblem(err); ok {
			return 0, nil, &hfToolError{problem}
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusBadRequest && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		raw, err := assembleChatStream(resp.Body, model, tgMaxChatReplyBytes)
		if freed := resp.Header.Get(hfFreedHeader); freed != "" && err == nil {
			raw = withJSONField(raw, "tiiny_freed", freed)
		}
		return resp.StatusCode, raw, openWebUITransportError("openwebui", err)
	}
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

// mcpChatModelHelp tells an MCP client which models a chat tool can run.
const mcpChatModelHelp = "a Tiiny model ID, or hf.co/<owner>/<repo>:<quant> for a HuggingFace GGUF " +
	"pulled into the Tiiny's Ollama; tiiny_list_models lists both"

// mcpChatModelProperty is the "model" argument of a tool that runs a chat
// model (a fresh map per schema).
func mcpChatModelProperty() map[string]any {
	return map[string]any{"type": "string", "description": "Optional model: " + mcpChatModelHelp + " (auto-detected if omitted)"}
}

// mcpChatModelsProperty is the "models" argument of tiiny_model_test.
func mcpChatModelsProperty() map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"},
		"description": "Models to test, each " + mcpChatModelHelp}
}

// remoteChatError is the error of a failed chat on the remote bridge: its
// OpenAI error as "code: message", or the status and body of another reply.
func remoteChatError(status int, raw []byte) error {
	var reply struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &reply) == nil && reply.Error.Message != "" && reply.Error.Code != "" {
		return fmt.Errorf("%s: %s", reply.Error.Code, reply.Error.Message)
	}
	return fmt.Errorf("HTTP %d: %s", status, string(raw))
}
