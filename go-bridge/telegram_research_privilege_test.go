package main

import (
	"testing"
	"time"
)

// waitResearchJob waits until the research job for query has ended.
func waitResearchJob(t *testing.T, query string) ResearchJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, job := range snapshotResearchJobs() {
			if job.Query == query && job.Status != "running" {
				return job
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("research job %q did not end", query)
	return ResearchJob{}
}

// /research is a user-level command, but its in-process request carries the
// admin token. A sender who is not an admin must not get admin privilege for
// an agent the research job runs (here through the default model).
func TestTelegramResearchRunsWithTheSendersPrivilege(t *testing.T) {
	cases := []struct {
		name       string
		user       int64
		wantRoute  string
		researched string
	}{
		{"non-admin", 8, routeModeLocal, "router settings for a non-admin"},
		{"admin", 7, routeModeAuto, "router settings for an admin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newTelegramAgentBridge(t, Config{BridgeToken: "admin-token", OfflineMode: true})
			bridge.cfg.DefaultModel = "tiiny-agent:router-helper"
			capture := &telegramCapture{}

			sendTelegramText(bridge, capture, tc.user, tc.user, "/research "+tc.researched)
			job := waitResearchJob(t, tc.researched)

			if got := bridge.routes.Get("codex").Mode; got != tc.wantRoute {
				t.Fatalf("route after /research = %q, want %q; job: %+v", got, tc.wantRoute, job)
			}
		})
	}
}
