package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// defaultHFTimeout is how long the bridge waits for the first reply bytes of
// an hf.co/ model when --hf-timeout is not set. The Tiiny's Ollama runs them
// on the CPU and may first have to load several GB into RAM, which takes
// minutes; the general --timeout (240 s) cut such requests off.
const defaultHFTimeout = 900 * time.Second

// newHFHTTPClient is a client for the OpenWebUI backend: the same dialer and
// limits as base, with the longer hf.co/ response-header timeout.
func newHFHTTPClient(base *http.Transport, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultHFTimeout
	}
	transport := base.Clone()
	transport.ResponseHeaderTimeout = timeout
	return &http.Client{Transport: transport}
}

// upstreamClient is the client for a request signed as authKind: hf.co/
// models ("openwebui") get the longer header timeout.
func (b *Bridge) upstreamClient(authKind string) *http.Client {
	if authKind == "openwebui" && b.hfHTTPClient != nil {
		return b.hfHTTPClient
	}
	return b.httpClient
}

// hfTimeout is the effective hf.co/ header timeout.
func (b *Bridge) hfTimeout() time.Duration {
	if b.cfg.HFTimeout > 0 {
		return b.cfg.HFTimeout
	}
	return defaultHFTimeout
}

// envIntOr reads a whole number from the environment, or def when it is
// unset or not a number.
func envIntOr(key string, def int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return def
	}
	return value
}

// hfLoadTimeoutError says an hf.co/ model did not answer in time, which on
// the Tiiny nearly always means Ollama is still loading it into RAM.
type hfLoadTimeoutError struct{ err error }

func (e *hfLoadTimeoutError) Error() string {
	return "The hf.co/ model did not answer in time (" + e.err.Error() + "). The Tiiny's Ollama runs it on the CPU " +
		"and is probably still loading it into RAM, or it does not fit next to the models already loaded. " +
		"Load it first with POST /router/hf/ollama/load (MCP tiiny_hf_load), check GET /router/hf/ollama/ps " +
		"(MCP tiiny_hf_ps), then retry; a larger --hf-timeout (TIINY_HF_TIMEOUT) waits longer."
}

func (e *hfLoadTimeoutError) Unwrap() error { return e.err }

// isTimeoutError reports whether err is a deadline or a transport timeout,
// not a client that went away.
func isTimeoutError(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

// hfLoadTimeoutProblem is the reply for an *hfLoadTimeoutError.
func hfLoadTimeoutProblem(err *hfLoadTimeoutError) hfProblem {
	return hfProblem{http.StatusGatewayTimeout, "server_error", "model_loading_timeout", err.Error()}
}
