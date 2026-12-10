package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const researchEgressToken = "test-admin-token"

// researchEgressFakes counts what a research job reached: the web search, the
// local model and the cloud model.
type researchEgressFakes struct {
	search, local, cloud atomic.Int64
}

func countingJSONServer(t *testing.T, hits *atomic.Int64, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// newResearchEgressBridge has web search allowed globally (no --offline), a
// fake search endpoint, a fake local model and a fake cloud model.
func newResearchEgressBridge(t *testing.T, cfg Config) (*Bridge, *researchEgressFakes) {
	t.Helper()
	isolateResearchJobs(t)
	fakes := &researchEgressFakes{}
	reply := `{"choices":[{"message":{"content":"report text"}}]}`
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fakes.search.Add(1)
		_, _ = w.Write([]byte(`<html><body>no results</body></html>`))
	}))
	t.Cleanup(search.Close)
	useTestWebSearch(t, search.URL)
	cfg.BridgeToken = researchEgressToken
	cfg.OpenAIUpstream = countingJSONServer(t, &fakes.local, reply).URL + "/v1"
	cfg.CloudOpenAIUpstream = countingJSONServer(t, &fakes.cloud, reply).URL
	cfg.CloudOpenAIAPIKey = "cloud-key"
	cfg.DefaultModel = "model-a"
	return newRouteTestBridge(t, cfg), fakes
}

func postResearchAs(t *testing.T, bridge *Bridge, query, egress string) ResearchJob {
	t.Helper()
	req := lanTestRequest(http.MethodPost, "/router/research", strings.NewReader(`{"query":"`+query+`"}`))
	req.Header.Set("Authorization", "Bearer "+researchEgressToken)
	if egress != "" {
		req.Header.Set("X-EGRESS", egress)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /router/research = %d %s, want 202", rec.Code, rec.Body.String())
	}
	return waitResearchJob(t, query)
}

func assertWebSearchSkipped(t *testing.T, job ResearchJob, fakes *researchEgressFakes, reason string) {
	t.Helper()
	if hits := fakes.search.Load(); hits != 0 {
		t.Fatalf("web search was contacted %d times, want none; job: %+v", hits, job)
	}
	if len(job.ToolsUnavailable) != 1 || job.ToolsUnavailable[0].Tool != "web_search" ||
		job.ToolsUnavailable[0].Reason != reason {
		t.Fatalf("job does not say why web search was skipped: %+v", job.ToolsUnavailable)
	}
}

// A caller in the default local route mode gets no web search: the job asks
// only the local model and says why the search was skipped.
func TestResearchInLocalRouteModeDoesNotSearchTheWeb(t *testing.T) {
	bridge, fakes := newResearchEgressBridge(t, Config{})

	job := postResearchAs(t, bridge, "local mode topic", "")

	assertWebSearchSkipped(t, job, fakes, toolReasonCallerLocal)
	if job.Status != "completed" || job.Report != "report text" || fakes.local.Load() != 1 || fakes.cloud.Load() != 0 {
		t.Fatalf("job did not answer from the local model: %+v local=%d cloud=%d", job, fakes.local.Load(), fakes.cloud.Load())
	}
}

// A caller in auto mode may leave the bridge, so the job searches the web.
func TestResearchInAutoRouteModeSearchesTheWeb(t *testing.T) {
	bridge, fakes := newResearchEgressBridge(t, Config{})
	setTestRouteMode(t, bridge, clientNameAdmin, routeModeAuto)

	job := postResearchAs(t, bridge, "auto mode topic", "")

	if hits := fakes.search.Load(); hits != 1 {
		t.Fatalf("web search hits = %d, want 1; job: %+v", hits, job)
	}
	if len(job.ToolsUnavailable) != 0 || job.Status != "completed" {
		t.Fatalf("auto-mode job: %+v", job)
	}
}

// An explicit X-EGRESS: local forbids the search even when the route mode
// would allow it, and the job's model call must not go to the cloud either.
func TestResearchWithLocalEgressHeaderNeverLeavesTheBridge(t *testing.T) {
	for _, mode := range []string{routeModeAuto, routeModeCloud} {
		t.Run(mode, func(t *testing.T) {
			bridge, fakes := newResearchEgressBridge(t, Config{})
			setTestRouteMode(t, bridge, clientNameAdmin, mode)

			job := postResearchAs(t, bridge, "header topic in "+mode, "local")

			assertWebSearchSkipped(t, job, fakes, researchReasonLocalHeader)
			if fakes.cloud.Load() != 0 {
				t.Fatalf("the job's model call went to the cloud: %+v", job)
			}
			if mode == routeModeCloud && (job.Status != "failed" || job.Error != researchCloudRefusal(clientNameAdmin)) {
				t.Fatalf("a cloud caller limited to local did not get a clear failure: %+v", job)
			}
		})
	}
}

// Telegram /research follows the route mode of the "telegram" client, not
// that of the admin token its in-process request carries.
func TestTelegramResearchFollowsTheTelegramRouteMode(t *testing.T) {
	cases := []struct {
		name, admin, telegram string
		wantSearches          int64
	}{
		{"telegram local, admin auto", routeModeAuto, routeModeLocal, 0},
		{"telegram auto, admin local", routeModeLocal, routeModeAuto, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, fakes := newResearchEgressBridge(t, Config{TGToken: "telegram-token", TGAllowedUsers: "7", TGAdminUsers: "7"})
			setTestRouteMode(t, bridge, clientNameAdmin, tc.admin)
			setTestRouteMode(t, bridge, "telegram", tc.telegram)
			capture := &telegramCapture{}
			query := "telegram topic " + tc.telegram

			bridge.handleTGMessage(context.Background(), capture.client(), &tgMessage{
				MessageID: 1, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Text: "/research " + query,
			})
			job := waitResearchJob(t, query)

			if hits := fakes.search.Load(); hits != tc.wantSearches {
				t.Fatalf("web search hits = %d, want %d; job: %+v", hits, tc.wantSearches, job)
			}
			if tc.wantSearches == 0 && !strings.Contains(capture.all(), "web_search") {
				t.Fatalf("the Telegram reply does not say web search was skipped: %s", capture.all())
			}
		})
	}
}
