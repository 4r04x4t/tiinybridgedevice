package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postTelegramResearchCommand runs /research through POST /router/telegram/command,
// the path the serverless bot (tgcloud) and the WebUI use, as the admin client.
func postTelegramResearchCommand(t *testing.T, bridge *Bridge, query, egress string) ResearchJob {
	t.Helper()
	body := `{"chat_id":7,"text":"/research ` + query + `"}`
	req := lanTestRequest(http.MethodPost, "/router/telegram/command", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+researchEgressToken)
	req.Header.Set("Content-Type", "application/json")
	if egress != "" {
		req.Header.Set("X-EGRESS", egress)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /router/telegram/command = %d %s, want 200", rec.Code, rec.Body.String())
	}
	return waitResearchJob(t, query)
}

// /research through POST /router/telegram/command follows the route mode of
// the "telegram" client, not the local route mode of the admin caller.
func TestTelegramCommandResearchFollowsTheTelegramRouteMode(t *testing.T) {
	cases := []struct {
		telegram          string
		wantLocal, wantUp int64
	}{
		{routeModeAuto, 1, 0},
		{routeModeCloud, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.telegram, func(t *testing.T) {
			bridge, fakes := newResearchEgressBridge(t, Config{})
			setTestRouteMode(t, bridge, clientNameAdmin, routeModeLocal)
			setTestRouteMode(t, bridge, "telegram", tc.telegram)

			job := postTelegramResearchCommand(t, bridge, "command topic "+tc.telegram, "")

			if hits := fakes.search.Load(); hits != 1 || len(job.ToolsUnavailable) != 0 {
				t.Fatalf("web search hits = %d, want 1; job: %+v", hits, job)
			}
			if job.Status != "completed" || fakes.local.Load() != tc.wantLocal || fakes.cloud.Load() != tc.wantUp {
				t.Fatalf("job: %+v local=%d cloud=%d", job, fakes.local.Load(), fakes.cloud.Load())
			}
		})
	}
}

// An explicit X-EGRESS: local on the outer request still keeps the job off
// the web, whatever the telegram client's route mode allows.
func TestTelegramCommandResearchKeepsTheCallersLocalEgressHeader(t *testing.T) {
	bridge, fakes := newResearchEgressBridge(t, Config{})
	setTestRouteMode(t, bridge, clientNameAdmin, routeModeAuto)
	setTestRouteMode(t, bridge, "telegram", routeModeAuto)

	job := postTelegramResearchCommand(t, bridge, "command header topic", "local")

	if hits := fakes.search.Load(); hits != 0 || len(job.ToolsUnavailable) != 1 {
		t.Fatalf("web search hits = %d, want 0; job: %+v", hits, job)
	}
	if fakes.cloud.Load() != 0 {
		t.Fatalf("the job's model call went to the cloud: %+v", job)
	}
}
