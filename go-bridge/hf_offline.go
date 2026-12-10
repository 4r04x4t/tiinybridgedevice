package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// The router often has no internet of its own: no WAN link, no default
// route, no DNS. Only the Tiiny reaches HuggingFace, over its own Wi-Fi.
// These helpers tell that case apart from a real answer of HuggingFace.

const (
	preflightSkippedRouterOffline = "skipped_router_offline"
	preflightSkippedOfflineMode   = "skipped_offline_mode"
	hfCodeRouterOffline           = "router_offline"
)

// hfHTTPClient builds the client for requests to HuggingFace (or the
// hfBaseURL fake in tests). Private targets are allowed only off the real hub.
var hfHTTPClient = func(timeout time.Duration, host string) *http.Client {
	return newPinnedHostHTTPClient(timeout, host, !strings.EqualFold(host, "huggingface.co"))
}

// isRouterOfflineError reports whether err means the router itself cannot
// reach the internet: a failed DNS lookup, or no route to the network.
func isRouterOfflineError(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) ||
		errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH)
}

var preflightSkipNotes = map[string]string{
	preflightSkippedRouterOffline: "The model size was not checked because the router has no internet connection; the Tiiny downloads the model itself.",
	preflightSkippedOfflineMode:   "The model size was not checked because the bridge runs in --offline mode; the Tiiny downloads the model itself.",
}

// forwardPullWithPreflightNote sends the pull to the Tiiny and tells the
// client that the size check was skipped: as the first NDJSON progress line
// of a streamed pull, or as fields of the JSON reply otherwise.
func (b *Bridge) forwardPullWithPreflightNote(w http.ResponseWriter, r *http.Request, body []byte, stream bool, note string) {
	resp, err := b.openWebUIRequest(r, http.MethodPost, "/ollama/api/pull", body)
	if err != nil {
		writeOpenWebUIError(w, err)
		return
	}
	w.Header().Set("X-Tiiny-Preflight", note)
	if resp.StatusCode >= 400 {
		writeOpenWebUIResponse(w, resp)
		return
	}
	defer resp.Body.Close()
	notice := map[string]any{"status": preflightSkipNotes[note], "preflight": note}
	if stream {
		line, _ := json.Marshal(notice)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(append(line, '\n'))
		_, _ = copyAndFlush(w, resp.Body)
		return
	}
	reply := map[string]any{}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = json.Unmarshal(raw, &reply)
	reply["preflight"] = note
	reply["preflight_message"] = notice["status"]
	writeJSON(w, resp.StatusCode, reply)
}

// runHFPullPreflight checks the size of the file a pull will fetch. It skips
// the check, and says why, when the bridge runs in --offline mode or when the
// router cannot reach HuggingFace at all; a real answer of HuggingFace (the
// file is missing or too large) still returns a problem.
func (b *Bridge) runHFPullPreflight(ctx context.Context, model string) (string, *hfPullProblem) {
	if b.cfg.OfflineMode {
		return preflightSkippedOfflineMode, nil
	}
	problem := b.hfPullPreflight(ctx, model)
	if problem != nil && problem.code == hfCodeRouterOffline {
		return preflightSkippedRouterOffline, nil
	}
	return "", problem
}
