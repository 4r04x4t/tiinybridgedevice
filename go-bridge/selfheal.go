package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

var panicCount atomic.Int64

func recordBridgePanic(name string, recovered any, stack []byte) {
	panicCount.Add(1)
	line := fmt.Sprintf("%s [%s] panic: %v\n%s\n", time.Now().UTC().Format(time.RFC3339), name, recovered, string(stack))
	_ = os.WriteFile("/tmp/tiiny-bridge-crash.log", []byte(line), 0600)
}

type upstreamBreaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
	threshold int
	cooldown  time.Duration
}

func newUpstreamBreaker(threshold int, cooldown time.Duration) *upstreamBreaker {
	return &upstreamBreaker{threshold: threshold, cooldown: cooldown}
}

func (cb *upstreamBreaker) Allow() bool {
	if cb == nil {
		return true
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.openUntil.IsZero() {
		return true
	}
	if time.Now().After(cb.openUntil) {
		// Half-open: allow one probe
		cb.openUntil = time.Time{}
		cb.failures = cb.threshold - 1
		return true
	}
	return false
}

func (cb *upstreamBreaker) RecordSuccess() {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	cb.failures = 0
	cb.openUntil = time.Time{}
	cb.mu.Unlock()
}

func (cb *upstreamBreaker) RecordFailure() {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	cb.failures++
	if cb.failures >= cb.threshold {
		cb.openUntil = time.Now().Add(cb.cooldown)
	}
	cb.mu.Unlock()
}

func (b *Bridge) recoverMiddleware(w http.ResponseWriter, r *http.Request) {
	if recovered := recover(); recovered != nil {
		recordSupervisorPanic("http:"+r.URL.Path, recovered, debug.Stack())
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": map[string]any{
				"message": "internal server error",
				"type":    "server_error",
				"code":    "internal_error",
			},
		})
	}
}

func bridgeStatePath() string {
	const dir = "/etc/tiiny-bridge/state"
	if err := os.MkdirAll(dir, 0700); err == nil {
		return dir + "/bridge-state.json"
	}
	return "/tmp/tiiny-bridge-state.json"
}

func (b *Bridge) saveBridgeState() {
	st := map[string]any{
		"pinned_model":  b.getPinnedModel(),
		"default_model": b.cfg.DefaultModel,
		"updated_at":    time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	p := bridgeStatePath()
	tmp := p + ".tmp"
	if os.WriteFile(tmp, raw, 0600) == nil {
		_ = os.Rename(tmp, p)
	}
}
