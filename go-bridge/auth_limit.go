package main

import (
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
		return exponentialBackoff(state.failures)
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
	if b.cfg.TGToken == "" {
		return
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	b.goSafe("auth-lockout-alert", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for chatID := range allowed {
			b.tgSendMessage(ctx, b.httpClient, chatID, fmt.Sprintf("Bridge auth lockout: %s", remoteIP))
		}
	})
}
