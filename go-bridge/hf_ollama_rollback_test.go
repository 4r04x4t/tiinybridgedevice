package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestOpenWebUIRotationRejectRestoresBootstrapCredential(t *testing.T) {
	originalDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = originalDir })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auths/signin":
			_, _ = w.Write([]byte(`{"token":"bootstrap-session"}`))
		case "/api/v1/auths/update/password":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	bridge, err := newBridge(Config{
		DeviceIP:                   base.Host,
		OpenWebUIBootstrapEmail:    "bootstrap@example.invalid",
		OpenWebUIBootstrapPassword: "bootstrap-password",
		OpenAIUpstream:             "http://127.0.0.1:1/v1",
		AnthropicUp:                "http://127.0.0.1:1",
		OllamaUp:                   "http://127.0.0.1:1",
		Timeout:                    time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	email, password, rotationErr := bridge.rotateOpenWebUIBootstrap(context.Background(), base)
	if rotationErr == nil {
		t.Fatal("definite password rejection returned success")
	}
	if email != "" || password != "" {
		t.Fatal("rejected rotation returned a new credential")
	}
	raw, err := os.ReadFile(openWebUICredFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["email"] != "bootstrap@example.invalid" || saved["password"] != "bootstrap-password" {
		t.Fatalf("saved credential was not rolled back: %#v", saved)
	}
}

func TestOpenWebUIRotationNetworkErrorKeepsWrittenCredential(t *testing.T) {
	originalDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = originalDir })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auths/signin":
			_, _ = w.Write([]byte(`{"token":"bootstrap-session"}`))
		case "/api/v1/auths/update/password":
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("test server does not support hijacking")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	bridge, err := newBridge(Config{
		OpenWebUIBootstrapEmail:    "bootstrap@example.invalid",
		OpenWebUIBootstrapPassword: "bootstrap-password",
		OpenAIUpstream:             "http://127.0.0.1:1/v1",
		AnthropicUp:                "http://127.0.0.1:1",
		OllamaUp:                   "http://127.0.0.1:1",
		Timeout:                    time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	email, password, rotationErr := bridge.rotateOpenWebUIBootstrap(context.Background(), base)
	if rotationErr != nil {
		t.Fatalf("ambiguous network failure = %v", rotationErr)
	}
	if email != "bootstrap@example.invalid" || password == "" || password == "bootstrap-password" {
		t.Fatalf("network failure credential = %q/%q", email, password)
	}
	raw, err := os.ReadFile(openWebUICredFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	// The outcome is unknown, so the file must keep the previous password next
	// to the pending one until a sign-in proves which of them is in force.
	if saved["email"] != email || saved["pending_password"] != password || saved["password"] != "bootstrap-password" {
		t.Fatal("saved credential does not hold both the previous and the pending password")
	}
}
