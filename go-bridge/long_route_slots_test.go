package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// tryRouteSlot asks for the slot of path and gives up quickly, so a blocked
// slot fails the test instead of stalling it.
func tryRouteSlot(t *testing.T, bridge *Bridge, method, path string) (func(), *httptest.ResponseRecorder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	t.Cleanup(cancel)
	rec := httptest.NewRecorder()
	release, ok := bridge.acquireBridgeRouteSlot(rec, httptest.NewRequest(method, path, nil).WithContext(ctx))
	if !ok {
		return nil, rec
	}
	return release, rec
}

func TestLongRunningRoutesAreExactAdminPaths(t *testing.T) {
	cases := map[string]bool{
		"/router/hf/ollama/pull":       true,
		"/router/logs/stream":          true,
		"/router/hf/import/events":     true,
		"/router/hf/ollama/pull/extra": false,
		"/router/agents/job-1/events":  false,
		"/router/anything/events":      false,
		"/v1/files/events":             false,
		"/webapp/8080/events":          false,
		"/events":                      false,
	}
	for path, want := range cases {
		if got := isLongRunningAdminRoute(path); got != want {
			t.Errorf("isLongRunningAdminRoute(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestOpenStreamsDoNotBlockModelPulls(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for _, held := range []struct{ method, path string }{
		{http.MethodGet, "/router/logs/stream"},
		{http.MethodGet, "/router/hf/import/events"},
		{http.MethodPost, "/v1/files/events"},
		{http.MethodPost, "/anything/ending/in/events"},
	} {
		if release, rec := tryRouteSlot(t, bridge, held.method, held.path); release == nil {
			t.Fatalf("%s was refused: %d %s", held.path, rec.Code, rec.Body.String())
		}
	}
	release, rec := tryRouteSlot(t, bridge, http.MethodPost, "/router/hf/ollama/pull")
	if release == nil {
		t.Fatalf("a model pull was refused while only streams were open: %d %s", rec.Code, rec.Body.String())
	}
	if second, rec := tryRouteSlot(t, bridge, http.MethodPost, "/router/hf/ollama/pull"); second != nil {
		t.Fatal("two model pulls ran at the same time")
	} else {
		assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "pull_busy")
	}
	release()
	if again, _ := tryRouteSlot(t, bridge, http.MethodPost, "/router/hf/ollama/pull"); again == nil {
		t.Fatal("the pull slot was not released")
	}
}

func TestLogStreamsHaveTheirOwnSmallLimit(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	limit := longRunningRouteLimits["/router/logs/stream"]
	if limit < 2 || limit > 8 {
		t.Fatalf("log stream limit = %d, want a small number above one", limit)
	}
	var releases []func()
	for i := 0; i < limit; i++ {
		release, rec := tryRouteSlot(t, bridge, http.MethodGet, "/router/logs/stream")
		if release == nil {
			t.Fatalf("log stream %d of %d was refused: %d", i+1, limit, rec.Code)
		}
		releases = append(releases, release)
	}
	extra, rec := tryRouteSlot(t, bridge, http.MethodGet, "/router/logs/stream")
	if extra != nil {
		t.Fatalf("log stream %d was accepted above the limit", limit+1)
	}
	assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "stream_limit")
	releases[0]()
	if again, _ := tryRouteSlot(t, bridge, http.MethodGet, "/router/logs/stream"); again == nil {
		t.Fatal("a closed log stream did not free its slot")
	}
}
