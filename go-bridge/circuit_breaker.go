package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	circuitFailureThreshold = 5
	circuitOpenDuration     = 30 * time.Second
	// circuitProbeTimeout bounds how long one caller may hold the single
	// half-open probe. A holder that never reports a result (it returned early
	// or panicked) would otherwise keep the circuit closed to everyone forever.
	circuitProbeTimeout = time.Minute
)

type upstreamCircuit struct {
	Failures      int       `json:"failures"`
	State         string    `json:"state"`
	OpenUntil     time.Time `json:"open_until,omitempty"`
	halfOpenInUse bool
	probeStarted  time.Time
}

type CircuitBreakers struct {
	mu     sync.Mutex
	states map[string]*upstreamCircuit
	now    func() time.Time
}

func NewCircuitBreakers() *CircuitBreakers {
	return &CircuitBreakers{
		states: make(map[string]*upstreamCircuit),
		now:    time.Now,
	}
}

func (c *CircuitBreakers) Allow(target string) (bool, string) {
	key := circuitKey(target)
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.states[key]
	if state == nil {
		state = &upstreamCircuit{State: "closed"}
		c.states[key] = state
	}
	if state.State == "open" && now.Before(state.OpenUntil) {
		return false, key
	}
	if state.State == "open" {
		state.State = "half-open"
	}
	if state.State == "half-open" {
		if state.halfOpenInUse && now.Sub(state.probeStarted) < circuitProbeTimeout {
			return false, key
		}
		state.halfOpenInUse = true
		state.probeStarted = now
	}
	return true, key
}

func (c *CircuitBreakers) Record(target string, success bool) {
	key := circuitKey(target)
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.states[key]
	if state == nil {
		state = &upstreamCircuit{State: "closed"}
		c.states[key] = state
	}
	if success {
		state.Failures = 0
		state.State = "closed"
		state.OpenUntil = time.Time{}
		state.halfOpenInUse = false
		return
	}
	state.Failures++
	state.halfOpenInUse = false
	if state.Failures >= circuitFailureThreshold || state.State == "half-open" {
		state.State = "open"
		state.OpenUntil = c.now().Add(circuitOpenDuration)
	}
}

// RecordError records an upstream call that returned no response. When the
// caller's own context has ended (the client went away, or the client's
// deadline passed) the error says nothing about the upstream's health: the
// failure is not counted and only a held half-open probe is handed back.
func (c *CircuitBreakers) RecordError(ctx context.Context, target string, err error) {
	if err == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		c.Release(target)
		return
	}
	c.Record(target, false)
}

// Release gives back a half-open probe without judging the upstream. Use it
// on every path that was allowed through but never reached the upstream.
func (c *CircuitBreakers) Release(target string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state := c.states[circuitKey(target)]; state != nil {
		state.halfOpenInUse = false
	}
}

func (c *CircuitBreakers) Snapshot() map[string]upstreamCircuit {
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot := make(map[string]upstreamCircuit, len(c.states))
	for key, state := range c.states {
		copy := *state
		copy.halfOpenInUse = false
		snapshot[key] = copy
	}
	return snapshot
}

func circuitKey(target string) string {
	parsed, err := url.Parse(target)
	if err != nil || parsed.Host == "" {
		return target
	}
	return parsed.Scheme + "://" + parsed.Host
}

func circuitResponseHealthy(status int) bool {
	return status < http.StatusInternalServerError || status == 529
}

func (b *Bridge) switchToDegradedModel(
	ctx context.Context,
	request *http.Request,
	reqMap map[string]any,
	baseURL,
	baseHost string,
) (targetURL, hostHeader, authKind, model string, raw []byte, ok bool) {
	current, _ := reqMap["model"].(string)
	next, found := nextFallbackModel(b.cfg.FallbackChain, current)
	if !found {
		return "", "", "", "", nil, false
	}
	reqMap["model"] = next
	raw, err := json.Marshal(reqMap)
	if err != nil {
		return "", "", "", "", nil, false
	}
	if !strings.HasPrefix(next, "hf.co/") {
		b.ensureModelRunning(ctx, next)
	}
	targetURL, hostHeader, authKind = baseURL, baseHost, "tiiny"
	if routedURL, routedHost, routedAuth := b.resolveInferenceTarget(next, request.URL.Path); routedURL != "" {
		targetURL, hostHeader, authKind = routedURL, routedHost, routedAuth
	}
	return targetURL, hostHeader, authKind, next, raw, true
}
