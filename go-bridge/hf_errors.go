package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// hf.co/ models are served by the Tiiny's OpenWebUI backend (its Ollama),
// which only the bridge reaches. The errors below say which part failed and
// what to do, in the same words on every route, so a failure of that private
// backend never reads like a bad bridge token.

// openWebUIUnavailableError says the OpenWebUI backend could not be reached
// or started, so the request was not sent.
type openWebUIUnavailableError struct{ err error }

func (e *openWebUIUnavailableError) Error() string {
	return "The Tiiny's OpenWebUI/Ollama backend, which serves hf.co/ models, is not reachable: " +
		e.err.Error() + ". The bridge tries to start it (webapp wa-openwebui); retry in a moment, " +
		"or check GET /router/hf/ollama/status."
}

func (e *openWebUIUnavailableError) Unwrap() error { return e.err }

// hfProblem is one clear error reply for a request to an hf.co/ model.
type hfProblem struct {
	status  int
	errType string
	code    string
	message string
}

// openWebUISendProblem maps an error that stopped an hf.co/ request before or
// while it was sent. It reports false for any other error.
func openWebUISendProblem(err error) (hfProblem, bool) {
	var unavailable *openWebUIUnavailableError
	if errors.As(err, &unavailable) {
		return hfProblem{http.StatusServiceUnavailable, "server_error", "openwebui_unavailable", unavailable.Error()}, true
	}
	var timeout *hfLoadTimeoutError
	if errors.As(err, &timeout) {
		return hfLoadTimeoutProblem(timeout), true
	}
	var authErr *openWebUIAuthError
	if errors.As(err, &authErr) {
		return hfProblem{http.StatusBadGateway, "server_error", "openwebui_auth_failed", authErr.Error()}, true
	}
	return hfProblem{}, false
}

// isDialError reports whether err means nothing answered at the address.
func isDialError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

// classifyOpenWebUIError wraps a failed OpenWebUI sign-in: a backend that
// does not answer (or has no address) is unavailable, anything else is a
// sign-in failure. An error that is already classified stays as it is.
func classifyOpenWebUIError(err error) error {
	if _, classified := openWebUISendProblem(err); classified {
		return err
	}
	var statusErr *upstreamStatusError
	if isDialError(err) || (errors.As(err, &statusErr) && statusErr.status == http.StatusServiceUnavailable) {
		return &openWebUIUnavailableError{err: err}
	}
	return &openWebUIAuthError{err: err}
}

func (p hfProblem) writeOpenAI(w http.ResponseWriter) {
	writeOpenAIError(w, p.status, p.errType, p.code, p.message)
}

// writeHFSendError answers err in the OpenAI shape when it is an hf.co/
// backend failure and reports whether it did.
func writeHFSendError(w http.ResponseWriter, err error) bool {
	problem, ok := openWebUISendProblem(err)
	if ok {
		problem.writeOpenAI(w)
	}
	return ok
}

// hfUpstreamProblem maps an error reply of the OpenWebUI backend for an
// hf.co/ model to a clear problem: a model that was never pulled, or a GGUF
// without a tool template that was sent tools. It reports false for any
// other reply, which keeps its own status and text.
func hfUpstreamProblem(model string, status int, raw []byte) (hfProblem, bool) {
	detail := upstreamErrorDetail(raw)
	if problem, ok := hfMemoryProblem(model, detail); ok {
		return problem, true
	}
	lower := strings.ToLower(detail)
	switch {
	case strings.Contains(lower, "does not support tools"):
		return hfProblem{http.StatusBadRequest, "invalid_request_error", "model_no_tools", fmt.Sprintf(
			"Model %q does not support tool calling (its GGUF has no tool template), but the request sent tools. "+
				"Send the request without tools, or pick a model that supports them. OpenWebUI said: %s", model, detail)}, true
	case status < http.StatusInternalServerError && strings.Contains(lower, "not found") && strings.Contains(lower, "model"):
		return hfNotPulledProblem(model, detail), true
	}
	return hfProblem{}, false
}

// upstreamErrorDetail extracts the message of an upstream error body in the
// OpenWebUI ({"detail"}), Ollama ({"error"}) or OpenAI ({"error":{"message"}})
// shape, or returns the body itself, cut to a readable length.
func upstreamErrorDetail(raw []byte) string {
	var body struct {
		Detail  any `json:"detail"`
		Error   any `json:"error"`
		Message any `json:"message"`
	}
	if json.Unmarshal(raw, &body) == nil {
		for _, value := range []any{body.Detail, body.Error, body.Message} {
			if text := errorValueText(value); text != "" {
				return text
			}
		}
	}
	return truncateForRecord(strings.TrimSpace(string(raw)), 300)
}

func errorValueText(value any) string {
	switch v := value.(type) {
	case string:
		return truncateForRecord(strings.TrimSpace(v), 300)
	case map[string]any:
		return errorValueText(v["message"])
	}
	return ""
}

// writeHFProxyError answers an hf.co/ error reply that hfUpstreamProblem
// knows in the OpenAI shape. Any other reply is left for the normal error
// path, with its body put back unread.
func (b *Bridge) writeHFProxyError(w http.ResponseWriter, pipeline *proxyPipeline) bool {
	return b.writeHFUpstreamError(w, pipeline.response, pipeline.authKind, pipeline.localModel)
}

// writeHFUpstreamError is writeHFProxyError for one upstream reply.
func (b *Bridge) writeHFUpstreamError(w http.ResponseWriter, resp *http.Response, authKind, model string) bool {
	if authKind != "openwebui" || resp.StatusCode < http.StatusBadRequest {
		return false
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxProxyErrorResponseBytes))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	problem, ok := hfUpstreamProblem(model, resp.StatusCode, raw)
	if !ok {
		return false
	}
	b.tokens.RecordUpstreamError()
	problem.writeOpenAI(w)
	return true
}

// openWebUITransportError marks a send to the OpenWebUI backend that found
// nothing listening as unavailable and one that timed out as a model still
// loading; other errors, also one classified before, are returned unchanged.
func openWebUITransportError(authKind string, err error) error {
	if authKind != "openwebui" || err == nil {
		return err
	}
	if _, classified := openWebUISendProblem(err); classified {
		return err
	}
	if isDialError(err) {
		return &openWebUIUnavailableError{err: err}
	}
	if isTimeoutError(err) {
		return &hfLoadTimeoutError{err: err}
	}
	return err
}

func (p hfProblem) writeAnthropic(w http.ResponseWriter) {
	errType := "api_error"
	switch p.status {
	case http.StatusBadRequest:
		errType = "invalid_request_error"
	case http.StatusNotFound:
		errType = "not_found_error"
	}
	writeAnthropicError(w, p.status, errType, p.message, 0)
}

// writeHFSendFailure is writeHFSendError, but it names the closed data disk when
// that is why the OpenWebUI backend cannot be reached or signed in to.
func (b *Bridge) writeHFSendFailure(w http.ResponseWriter, err error) bool {
	if _, ok := openWebUISendProblem(err); ok && b.writeLockedDiskError(w) {
		return true
	}
	return writeHFSendError(w, err)
}

// writeHFSendErrorAnthropic is writeHFSendError for the Anthropic protocol.
func writeHFSendErrorAnthropic(w http.ResponseWriter, err error) bool {
	problem, ok := openWebUISendProblem(err)
	if ok {
		problem.writeAnthropic(w)
	}
	return ok
}

// hfNotPulledProblem says that model is not in the Tiiny's Ollama and how to
// pull it. detail is what OpenWebUI said, if anything.
func hfNotPulledProblem(model, detail string) hfProblem {
	message := fmt.Sprintf("Model %q is not pulled on the Tiiny's Ollama. Pull it first with: "+
		"tiiny-bridge --cli hf-pull %s, or POST /router/hf/ollama/pull with {\"model\":%q}.", model, model, model)
	if detail != "" {
		message += " OpenWebUI said: " + detail
	}
	return hfProblem{http.StatusNotFound, "invalid_request_error", "model_not_found", message}
}

// agentModelHTTPError is the error of an agent step whose model answered
// status: the clear hf.co/ message when there is one, else the raw reply.
func agentModelHTTPError(run *agentLoopState, status int, raw []byte) error {
	if run.authKind == "openwebui" {
		if problem, ok := hfUpstreamProblem(run.model, status, raw); ok {
			return &hfToolError{problem}
		}
	}
	return fmt.Errorf("HTTP %d: %s", status, string(raw))
}
