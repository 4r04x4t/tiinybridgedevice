package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBridgeAuthAdminAndWANPolicies(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:    "admin-token",
		ClientTokens:   "codex=client-token",
		OpenAIUpstream: local.URL + "/v1",
	})

	tests := []struct {
		name       string
		path       string
		token      string
		remoteAddr string
		wantStatus int
	}{
		{"admin model access", "/v1/models", "admin-token", "", http.StatusOK},
		{"client model access", "/v1/models", "client-token", "", http.StatusOK},
		{"missing token", "/v1/models", "", "", http.StatusUnauthorized},
		{"wrong token", "/v1/models", "wrong-token", "", http.StatusUnauthorized},
		{"client denied admin route", "/router/route", "client-token", "", http.StatusUnauthorized},
		{"admin route", "/router/route", "admin-token", "", http.StatusOK},
		{"WAN admin route", "/router/route", "admin-token", "198.51.100.20:4000", http.StatusForbidden},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.token != "" {
				req.Header.Set("Authorization", "Bearer "+test.token)
			}
			if test.remoteAddr != "" {
				req.RemoteAddr = test.remoteAddr
			}
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, req)
			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, test.wantStatus, rec.Body.String())
			}
			if test.wantStatus >= 400 {
				assertOpenAIErrorShape(t, rec)
			}
		})
	}

	bridge.cfg.AllowWANAdmin = true
	req := httptest.NewRequest(http.MethodGet, "/router/route", nil)
	req.RemoteAddr = "198.51.100.20:4000"
	req.Header.Set("Authorization", "Bearer admin-token")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed WAN admin status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthLockoutAlertUsesAllowedChats(t *testing.T) {
	requests := make(chan []byte, 1)
	bridge := newRouteTestBridge(t, Config{
		TGToken:        "test-telegram-token",
		TGAllowedUsers: "7",
	})
	bridge.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		requests <- body
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}, nil
	})}

	bridge.alertAuthLockout(context.Background(), "203.0.113.20")

	select {
	case body := <-requests:
		var payload struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.ChatID != 7 || !strings.Contains(payload.Text, "203.0.113.20") {
			t.Fatalf("alert payload = %#v", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("auth lockout alert was not sent")
	}
}

func TestTwoBridgesKeepSeparateClientTokens(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`))
	}))
	defer upstream.Close()
	first := newRouteTestBridge(t, Config{
		ClientTokens:   "alpha=token-a",
		OpenAIUpstream: upstream.URL + "/v1",
	})
	second := newRouteTestBridge(t, Config{
		ClientTokens:   "beta=token-b",
		OpenAIUpstream: upstream.URL + "/v1",
	})

	request := func(bridge *Bridge, token string, wantStatus int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"local","messages":[]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("token %q status = %d, want %d: %s", token, rec.Code, wantStatus, rec.Body.String())
		}
	}
	request(first, "token-a", http.StatusOK)
	request(first, "token-b", http.StatusUnauthorized)
	request(second, "token-b", http.StatusOK)
	request(second, "token-a", http.StatusUnauthorized)

	firstClients, _ := first.tokens.SnapshotWithClients()["clients"].(map[string]ClientUsage)
	secondClients, _ := second.tokens.SnapshotWithClients()["clients"].(map[string]ClientUsage)
	if _, ok := firstClients["alpha"]; !ok {
		t.Fatalf("first bridge clients = %#v", firstClients)
	}
	if _, ok := secondClients["beta"]; !ok {
		t.Fatalf("second bridge clients = %#v", secondClients)
	}
}

func assertOpenAIErrorShape(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid error JSON: %v: %s", err, rec.Body.String())
	}
	if payload.Error.Message == "" || payload.Error.Type == "" || payload.Error.Code == "" {
		t.Fatalf("incomplete OpenAI error shape: %s", rec.Body.String())
	}
}
