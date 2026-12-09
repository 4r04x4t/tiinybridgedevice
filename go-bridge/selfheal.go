package main

import (
	"context"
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

func (b *Bridge) goSafe(name string, fn func()) {
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				panicCount.Add(1)
				stack := string(debug.Stack())
				logEvent("error", "panic", fmt.Sprintf("goroutine %s panicked: %v", name, rec), nil)
				recordAudit(nil, "panic_"+name, "error", fmt.Sprintf("%v", rec))
				_ = os.WriteFile("/tmp/tiiny-bridge-crash.log", []byte(fmt.Sprintf("%s [%s] panic: %v\n%s\n", time.Now().UTC().Format(time.RFC3339), name, rec, stack)), 0600)
			}
		}()
		fn()
	}()
}

func (b *Bridge) goSafeLoop(ctx context.Context, name string, fn func()) {
	b.goSafe(name, func() {
		backoff := 2 * time.Second
		for {
			panicked := false
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						panicked = true
						panicCount.Add(1)
						logEvent("error", "panic", fmt.Sprintf("loop %s panicked: %v", name, rec), nil)
						_ = os.WriteFile("/tmp/tiiny-bridge-crash.log", []byte(fmt.Sprintf("%s [%s] loop panic: %v\n%s\n", time.Now().UTC().Format(time.RFC3339), name, rec, string(debug.Stack()))), 0600)
					}
				}()
				fn()
			}()
			if !panicked || ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 60*time.Second {
				backoff *= 2
			}
		}
	})
}

type upstreamBreaker struct {
	mu          sync.Mutex
	failures    int
	openUntil   time.Time
	threshold   int
	cooldown    time.Duration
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
	if rec := recover(); rec != nil {
		panicCount.Add(1)
		logEvent("error", "http_panic", fmt.Sprintf("handler %s %s panicked: %v", r.Method, r.URL.Path, rec), nil)
		_ = os.WriteFile("/tmp/tiiny-bridge-crash.log", []byte(fmt.Sprintf("%s [http %s] panic: %v\n%s\n", time.Now().UTC().Format(time.RFC3339), r.URL.Path, rec, string(debug.Stack()))), 0600)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": map[string]any{"message": "internal server error", "type": "server_error", "code": "internal_error"},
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

