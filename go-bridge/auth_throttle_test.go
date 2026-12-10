package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func authTestRequest(bridge *Bridge, method, path, body, token, remote string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

func TestAuthBackoffEndsAfterItsDelay(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	limiter := NewAuthFailureLimiter()
	limiter.now = func() time.Time { return now }
	for i := 0; i < authFailureLimit; i++ {
		limiter.Record("203.0.113.9")
	}
	if got := limiter.RetryAfter("203.0.113.9"); got != time.Second {
		t.Fatalf("backoff right after the 10th failure = %v, want 1s", got)
	}
	now = now.Add(1500 * time.Millisecond)
	if got := limiter.RetryAfter("203.0.113.9"); got != 0 {
		t.Fatalf("backoff 1.5s later = %v, want 0", got)
	}
	limiter.Record("203.0.113.9")
	if got := limiter.RetryAfter("203.0.113.9"); got != 2*time.Second {
		t.Fatalf("backoff after the 11th failure = %v, want 2s", got)
	}
}

func TestAdminIsNotLockedOutByClientTokenOnAdminRoute(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
	const lan = "192.168.1.50:40000"

	for i := 0; i < authFailureLimit+5; i++ {
		rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "client-token", lan)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("request %d with a client token on an admin route = %d, want 401", i, rec.Code)
		}
	}
	if rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "admin-token", lan); rec.Code != http.StatusOK {
		t.Fatalf("admin from the same address = %d %s", rec.Code, rec.Body.String())
	}
}

func TestWrongTokensAreStillThrottled(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	bridge.authFailures.now = func() time.Time { return now }
	const lan = "192.168.1.51:40000"

	for i := 0; i < authFailureLimit; i++ {
		authTestRequest(bridge, http.MethodGet, "/v1/models", "", "wrong-token", lan)
	}
	if rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "admin-token", lan); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("during backoff = %d, want 429", rec.Code)
	}
	now = now.Add(2 * time.Second)
	if rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "admin-token", lan); rec.Code != http.StatusOK {
		t.Fatalf("admin after the backoff = %d %s", rec.Code, rec.Body.String())
	}
}

func TestOnlyStreamedUploadPathsSkipTheBodyLimit(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/v1/files", true},
		{"/v1/audio/transcriptions", true},
		{"/v1/audio/translations", true},
		{"/manage/vault/v1/upload", true},
		{"/router/upload-sysupgrade", true},
		{"/router/upload-tplink", true},
		{"/v1/audio/speech", false},
		{"/v1/audio/anything-else", false},
		{"/router/upload-unknown", false},
		{"/router/hf/ollama/upload", false},
		{"/v1/chat/completions", false},
	}
	for _, tc := range cases {
		if got := isLargeUploadPath(tc.path); got != tc.want {
			t.Errorf("isLargeUploadPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestSpeechRequestBodyIsCapped(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("oversized speech request reached the upstream")
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})

	body := `{"input":"` + strings.Repeat("a", 5*1024*1024) + `"}`
	rec := authTestRequest(bridge, http.MethodPost, "/v1/audio/speech", body, "", "192.168.1.52:40000")

	if rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("oversized speech request = %d, want a 4xx", rec.Code)
	}
}
