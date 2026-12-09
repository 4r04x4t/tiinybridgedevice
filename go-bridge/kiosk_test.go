package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestKioskTokenAllowsOnlyReadOnlyRequests(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"local"}]}`))
	}))
	defer upstream.Close()
	bridge, err := newBridge(Config{
		OpenAIUpstream: upstream.URL + "/v1",
		AnthropicUp:    upstream.URL,
		OllamaUp:       upstream.URL,
		BridgeToken:    "admin-token",
		KioskToken:     "kiosk-token",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	read := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	read.Header.Set("Authorization", "Bearer kiosk-token")
	readRec := httptest.NewRecorder()
	bridge.ServeHTTP(readRec, read)
	if readRec.Code != http.StatusOK {
		t.Fatalf("read request = %d %s", readRec.Code, readRec.Body.String())
	}

	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"local"}`)),
		httptest.NewRequest(http.MethodGet, "/router/token", nil),
	} {
		request.Header.Set("Authorization", "Bearer kiosk-token")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, request)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "kiosk_read_only") {
			t.Fatalf("%s %s = %d %s", request.Method, request.URL.Path, rec.Code, rec.Body.String())
		}
	}

	admin := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"local"}`))
	admin.Header.Set("Authorization", "Bearer admin-token")
	adminRec := httptest.NewRecorder()
	bridge.ServeHTTP(adminRec, admin)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin token = %d %s", adminRec.Code, adminRec.Body.String())
	}
}

func TestKioskTokenDoesNotLeaveBridgeOpenByItself(t *testing.T) {
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		KioskToken:     "kiosk-token",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request = %d", rec.Code)
	}
}
