package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAuthFailureLimiterBackoffLockoutAndExpiry(t *testing.T) {
	limiter := NewAuthFailureLimiter()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }

	for i := 1; i < authFailureLimit; i++ {
		if delay, locked := limiter.Record("203.0.113.7"); delay != 0 || locked {
			t.Fatalf("failure %d = delay %s locked %v", i, delay, locked)
		}
	}
	delay, locked := limiter.Record("203.0.113.7")
	if delay != time.Second || locked {
		t.Fatalf("threshold = delay %s locked %v", delay, locked)
	}
	for i := authFailureLimit + 1; i < authLockoutLimit; i++ {
		_, _ = limiter.Record("203.0.113.7")
	}
	delay, locked = limiter.Record("203.0.113.7")
	if delay != authLockoutDuration || !locked {
		t.Fatalf("lockout = delay %s locked %v", delay, locked)
	}
	now = now.Add(authLockoutDuration)
	if delay := limiter.RetryAfter("203.0.113.7"); delay != 0 {
		t.Fatalf("expired lockout still blocked for %s", delay)
	}
}

func TestAuthFailureLimiterIsBounded(t *testing.T) {
	limiter := NewAuthFailureLimiter()
	for i := 0; i < authFailureMapMaximum+20; i++ {
		limiter.Record("198.51.100." + fmt.Sprint(i))
	}
	limiter.mu.Lock()
	count := len(limiter.entries)
	limiter.mu.Unlock()
	if count > authFailureMapMaximum {
		t.Fatalf("limiter retained %d entries", count)
	}
}

func TestBridgeAuthThrottleAndLoopbackExemption(t *testing.T) {
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		BridgeToken:    "admin-token",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	for attempt := 1; attempt < authFailureLimit; attempt++ {
		rec := serveInvalidAuth(bridge, "203.0.113.9:4100")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d", attempt, rec.Code)
		}
	}
	throttled := serveInvalidAuth(bridge, "203.0.113.9:4100")
	if throttled.Code != http.StatusTooManyRequests || throttled.Header().Get("Retry-After") == "" {
		t.Fatalf("throttle = %d %v %s", throttled.Code, throttled.Header(), throttled.Body.String())
	}

	for attempt := 0; attempt < authFailureLimit+2; attempt++ {
		rec := serveInvalidAuth(bridge, "127.0.0.1:4100")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("loopback attempt %d = %d", attempt, rec.Code)
		}
	}
}

func serveInvalidAuth(bridge *Bridge, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = remoteAddr
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}
