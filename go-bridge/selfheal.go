package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

var panicCount atomic.Int64
var bridgePrivateStateDir = "/etc/tiiny-bridge/state"

func recordBridgePanic(name string, recovered any, stack []byte) {
	panicCount.Add(1)
	_ = writePrivateStateAtomic("tiiny-bridge-crash.log", []byte(fmt.Sprintf(
		"%s [%s] panic recovered\n%s\n",
		time.Now().UTC().Format(time.RFC3339),
		name,
		string(stack),
	)))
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
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "bridge-state.json")
}

func ensurePrivateStateDir() (string, error) {
	dir := bridgePrivateStateDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("private state path is not a directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func writePrivateStateAtomic(name string, data []byte) error {
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, filepath.Join(dir, name))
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
	_ = writePrivateStateAtomic("bridge-state.json", raw)
}
