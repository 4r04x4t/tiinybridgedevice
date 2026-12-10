package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestCloudRouteNonCloudPathsStayLocal(t *testing.T) {
	cases := []struct {
		name   string
		tokens string
		budget string
		used   int64
	}{
		{name: "no cloud scope", tokens: "codex=tok:cloud=false"},
		{name: "budget used up", tokens: "codex=tok:cloud=true", budget: "10", used: 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.budget != "" {
				t.Setenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET", tc.budget)
			}
			var cloudHits, localHits atomic.Int32
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cloudHits.Add(1)
			}))
			defer cloud.Close()
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				localHits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer local.Close()
			bridge := newRouteTestBridge(t, Config{
				OpenAIUpstream:      local.URL + "/v1",
				ClientTokens:        tc.tokens,
				CloudOpenAIUpstream: cloud.URL,
				CloudOpenAIAPIKey:   "cloud-key",
			})
			if tc.used > 0 {
				bridge.tokens.RecordCloudUsage(tc.used, 0)
			}
			setTestRouteMode(t, bridge, "codex", routeModeCloud)

			rec := routeTestRequest(bridge, http.MethodPost, "/v1/files", "file-body", "tok")

			if rec.Code != http.StatusNoContent || localHits.Load() != 1 || cloudHits.Load() != 0 {
				t.Fatalf("upload = %d local=%d cloud=%d %s", rec.Code, localHits.Load(), cloudHits.Load(), rec.Body.String())
			}
		})
	}
}
