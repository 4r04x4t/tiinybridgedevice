package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProxyStreamsBinaryRepliesInsteadOfBufferingThem(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(bytes.Repeat([]byte("A"), 64*1024))
		w.(http.Flusher).Flush()
		<-release
		_, _ = w.Write(bytes.Repeat([]byte("B"), 64*1024))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})
	front := httptest.NewServer(bridge)
	defer front.Close()

	resp, err := http.Post(front.URL+"/v1/audio/speech", "application/json", strings.NewReader(`{"input":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make(chan error, 1)
	go func() {
		_, readErr := io.ReadFull(resp.Body, make([]byte, 32*1024))
		first <- readErr
	}()
	select {
	case readErr := <-first:
		if readErr != nil {
			t.Fatalf("reading the first bytes: %v", readErr)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatalf("no bytes reached the client while the upstream was still sending: the reply was buffered whole")
	}
	close(release)
	rest, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/mpeg" || len(rest) != 96*1024 {
		t.Fatalf("status=%d type=%q remaining=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(rest))
	}
}

func TestProxyPassesOversizedJSONThroughUnchanged(t *testing.T) {
	big := `{"object":"blob","data":"` + strings.Repeat("x", maxProxyJSONResponseBytes+1024) + `"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, big)
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})

	rec := authTestRequest(bridge, http.MethodGet, "/v1/files/file-1/content", "", "", "192.168.1.98:40000")

	if rec.Code != http.StatusOK || rec.Body.String() != big {
		t.Fatalf("status=%d, body length %d, want %d identical bytes", rec.Code, rec.Body.Len(), len(big))
	}
}

func TestProxyBoundsUpstreamErrorBodies(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(bytes.Repeat([]byte("E"), 3*1024*1024))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})

	rec := authTestRequest(bridge, http.MethodGet, "/v1/files/file-1/content", "", "", "192.168.1.99:40000")

	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Error.Type == "" {
		t.Fatalf("error reply is not in the OpenAI shape: %v", err)
	}
	if rec.Code != http.StatusBadGateway || rec.Body.Len() > maxProxyErrorResponseBytes+4096 {
		t.Fatalf("status=%d, error body %d bytes, want at most about %d", rec.Code, rec.Body.Len(), maxProxyErrorResponseBytes)
	}
}
