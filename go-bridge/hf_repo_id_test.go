package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestResolveHFRepoRejectsNamesThatChangeTheURL(t *testing.T) {
	var hits atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"owner/name","siblings":[]}`))
	}))
	defer hub.Close()
	previous := hfBaseURL
	hfBaseURL = hub.URL
	t.Cleanup(func() { hfBaseURL = previous })
	bridge := newRouteTestBridge(t, Config{})

	bad := []string{
		"owner/name#fragment",
		"owner/name?blobs=false",
		"owner/../admin",
		"../../api/whoami-v2",
		"owner/name/extra",
		"owner/na me",
		"owner/name%2F..",
		"owner/",
		"/name",
		"owner",
	}
	for _, repo := range bad {
		if _, status, err := bridge.resolveHFRepo(context.Background(), repo, ""); err == nil || status != http.StatusBadRequest {
			t.Errorf("resolveHFRepo(%q) = status %d, err %v; want 400", repo, status, err)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("HuggingFace was contacted %d times for invalid repository names", got)
	}

	for _, repo := range []string{"Owner-1/Model_v2.5-GGUF", "hf.co/Owner-1/Model_v2.5-GGUF:Q4_K_M", "https://huggingface.co/Owner-1/Model_v2.5-GGUF"} {
		if _, status, err := bridge.resolveHFRepo(context.Background(), repo, "test-token"); err != nil || status != http.StatusOK {
			t.Errorf("resolveHFRepo(%q) = status %d, err %v; want 200", repo, status, err)
		}
	}
}
