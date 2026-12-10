package main

import (
	"errors"
	"net"
	"net/http"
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
// does not answer is unavailable, anything else is a sign-in failure.
func classifyOpenWebUIError(err error) error {
	if isDialError(err) {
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
