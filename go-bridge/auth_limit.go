package main

import (
	"os"
	"strings"
	"context"
	"fmt"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

const (
	authFailureLimit      = 10
	authLockoutLimit      = 50
	authFailureWindow     = 5 * time.Minute
	authLockoutDuration   = 15 * time.Minute
	authFailureMapMaximum = 256
)

type authFailureState struct {
	failures   int
	windowAt   time.Time
	lastAt     time.Time
	lockedTill time.Time
}

type AuthFailureLimiter struct {
	mu      sync.Mutex
	entries map[string]*authFailureState
	now     func() time.Time
}

func NewAuthFailureLimiter() *AuthFailureLimiter {
	return &AuthFailureLimiter{
		entries: make(map[string]*authFailureState),
		now:     time.Now,
	}
}

func (l *AuthFailureLimiter) Record(ip string) (delay time.Duration, newlyLocked bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.entryLocked(ip, now)
	if !state.lockedTill.IsZero() && now.Before(state.lockedTill) {
		return state.lockedTill.Sub(now), false
	}
	if !state.lockedTill.IsZero() && !now.Before(state.lockedTill) {
		state.failures = 0
		state.lockedTill = time.Time{}
		state.windowAt = now
	}
	if state.windowAt.IsZero() || now.Sub(state.windowAt) >= authFailureWindow {
		state.failures = 0
		state.windowAt = now
	}
	state.failures++
	state.lastAt = now
	if state.failures >= authLockoutLimit {
		state.lockedTill = now.Add(authLockoutDuration)
		return authLockoutDuration, true
	}
	if state.failures >= authFailureLimit {
		return exponentialBackoff(state.failures), false
	}
	return 0, false
}

func (l *AuthFailureLimiter) RetryAfter(ip string) time.Duration {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.entries[ip]
	if !ok {
		return 0
	}
	if !state.lockedTill.IsZero() {
		if now.Before(state.lockedTill) {
			return state.lockedTill.Sub(now)
		}
		delete(l.entries, ip)
		return 0
	}
	if now.Sub(state.windowAt) >= authFailureWindow {
		delete(l.entries, ip)
		return 0
	}
	if state.failures >= authFailureLimit {
		if wait := state.lastAt.Add(exponentialBackoff(state.failures)).Sub(now); wait > 0 {
			return wait
		}
	}
	return 0
}

func (l *AuthFailureLimiter) Clear(ip string) {
	l.mu.Lock()
	delete(l.entries, ip)
	l.mu.Unlock()
}

func (l *AuthFailureLimiter) entryLocked(ip string, now time.Time) *authFailureState {
	if state, ok := l.entries[ip]; ok {
		return state
	}
	if len(l.entries) >= authFailureMapMaximum {
		l.evictOldestLocked()
	}
	state := &authFailureState{windowAt: now, lastAt: now}
	l.entries[ip] = state
	return state
}

func (l *AuthFailureLimiter) evictOldestLocked() {
	type entry struct {
		ip   string
		last time.Time
	}
	entries := make([]entry, 0, len(l.entries))
	for ip, state := range l.entries {
		entries = append(entries, entry{ip: ip, last: state.lastAt})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].last.Before(entries[j].last) })
	if len(entries) > 0 {
		delete(l.entries, entries[0].ip)
	}
}

func exponentialBackoff(failures int) time.Duration {
	exponent := failures - authFailureLimit
	if exponent > 8 {
		exponent = 8
	}
	return time.Duration(1<<exponent) * time.Second
}

func requestRemoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

func isLoopbackRemote(remoteAddr string) bool {
	ip := net.ParseIP(requestRemoteIP(remoteAddr))
	return ip != nil && ip.IsLoopback()
}

func writeAuthThrottle(w http.ResponseWriter, delay time.Duration) {
	seconds := int((delay + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", fmt.Sprint(seconds))
	writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", "auth_throttled", "Too many authentication failures; retry later")
}

func (b *Bridge) alertAuthLockout(_ context.Context, remoteIP string) {
	b.sendBridgeAlert("auth-lockout", fmt.Sprintf("Bridge auth lockout: %s", remoteIP))
}

// warnIfAdminRoutesDisabled tells the operator why /router/* answers 401 when
// scoped tokens are configured without an admin bridge token.
func warnIfAdminRoutesDisabled(cfg Config) {
	if cfg.BridgeToken == "" && (cfg.ClientTokens != "" || cfg.KioskToken != "") {
		logEvent("warn", "auth", "admin routes are disabled: client or kiosk tokens are set but no bridge token; set BRIDGE_AUTH_TOKEN to administer the bridge", nil)
	}
}

// checkListenAuth refuses to serve a non-loopback address without an admin
// bridge token. The OpenWrt init script already does this; the binary enforces
// it too so that a systemd unit or a manual start cannot expose an open
// bridge. TIINY_INSECURE_NO_AUTH=true is the explicit opt-out.
func checkListenAuth(cfg Config) error {
	host, _, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return nil // the listener reports a malformed address itself
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	if cfg.BridgeToken != "" || strings.EqualFold(os.Getenv("TIINY_INSECURE_NO_AUTH"), "true") {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s without a bridge token: set BRIDGE_AUTH_TOKEN, listen on 127.0.0.1, or set TIINY_INSECURE_NO_AUTH=true", cfg.ListenAddr)
}
