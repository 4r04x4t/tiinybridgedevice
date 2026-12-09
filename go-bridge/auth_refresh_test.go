package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyRefreshesTiinyAuthWithoutUsingClientCredential(t *testing.T) {
	var loginCalls, inferenceCalls atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/account/auth":
			loginCalls.Add(1)
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["password"] != "configured-device-password" {
				t.Errorf("login password = %q", body["password"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"fresh-device-token"}`))
		case "/v1/models":
			inferenceCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer fresh-device-token" {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "expired"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer device.Close()
	bridge, err := newBridge(Config{
		DeviceIP:       strings.TrimPrefix(device.URL, "http://"),
		OpenAIUpstream: device.URL + "/v1",
		AnthropicUp:    device.URL,
		OllamaUp:       device.URL,
		TiinyAPIKey:    "stale-device-token",
		TiinyPassword:  "configured-device-password",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer client-owned-secret")
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("proxy = %d %s", recorder.Code, recorder.Body.String())
	}
	if loginCalls.Load() != 1 || inferenceCalls.Load() != 2 {
		t.Fatalf("calls login=%d inference=%d", loginCalls.Load(), inferenceCalls.Load())
	}
}

func TestEnsureAuthNeverUsesClientCredentialAsDevicePassword(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected login request with no configured password: %s", r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer device.Close()
	bridge, err := newBridge(Config{
		DeviceIP:       strings.TrimPrefix(device.URL, "http://"),
		OpenAIUpstream: device.URL + "/v1",
		AnthropicUp:    device.URL,
		OllamaUp:       device.URL,
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.Header.Set("Authorization", "Bearer client-owned-secret")
	bridge.ensureAuthFromRequest(request.Context(), request)
	if bridge.auth.Get() != "" {
		t.Fatal("client credential became Tiiny token")
	}
}
