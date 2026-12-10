package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// noFlushWriter hides the recorder's Flush method.
type noFlushWriter struct{ http.ResponseWriter }

func TestAdminHandlersAnswerErrorsInTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	cases := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		path    string
		body    string
		status  int
	}{
		{"info method", bridge.handleRouterInfo, http.MethodPost, "/router/info", "", 405},
		{"autostart method", bridge.handleRouterAutoStart, http.MethodDelete, "/router/autostart", "", 405},
		{"devices method", bridge.handleRouterDevices, http.MethodPost, "/router/devices", "", 405},
		{"device select method", bridge.handleRouterDeviceSelect, http.MethodGet, "/router/devices/select", "", 405},
		{"telegram method", bridge.handleRouterTelegram, http.MethodPut, "/router/telegram", "", 405},
		{"selftest method", bridge.handleRouterSelfTest, http.MethodPost, "/router/selftest", "", 405},
		{"factory reset method", bridge.handleRouterFactoryReset, http.MethodGet, "/router/factory-reset", "", 405},
		{"hf search method", bridge.handleRouterHFSearch, http.MethodDelete, "/router/hf/search", "", 405},
		{"hf files method", bridge.handleRouterHFFiles, http.MethodDelete, "/router/hf/files", "", 405},
		{"client config method", bridge.handleRouterClientConfig, http.MethodDelete, "/router/client-config", "", 405},
		{"time bad timestamp", bridge.handleRouterTime, http.MethodPost, "/router/time", `{"unix":1}`, 400},
		{"dyndns method", bridge.handleRouterDynDNS, http.MethodPut, "/router/dyndns", "", 405},
		{"hf resolve method", bridge.handleRouterHFResolve, http.MethodDelete, "/router/hf/resolve", "", 405},
		{"hf sharded method", bridge.handleRouterHFOllamaSharded, http.MethodGet, "/router/hf/ollama/sharded", "", 405},

		{"modeltest method", bridge.handleRouterModelTest, http.MethodPut, "/router/modeltest", "", 405},
		{"modeltest unknown run", bridge.handleRouterModelTest, http.MethodGet, "/router/modeltest/no-such-run", "", 404},
		{"modeltest bad json", bridge.handleRouterModelTest, http.MethodPost, "/router/modeltest", "{", 400},
		{"modeltest no models", bridge.handleRouterModelTest, http.MethodPost, "/router/modeltest", `{"models":[]}`, 400},
		{"modeltest unknown suite", bridge.handleRouterModelTest, http.MethodPost, "/router/modeltest", `{"models":["m"],"suite":"nope"}`, 400},

		{"research no query", bridge.handleRouterResearch, http.MethodPost, "/router/research", `{}`, 400},
		{"research method", bridge.handleRouterResearch, http.MethodDelete, "/router/research", "", 405},
		{"research unknown job", bridge.handleRouterResearch, http.MethodGet, "/router/research/no-such-job", "", 404},

		{"presets no name", bridge.handleRouterPresets, http.MethodPost, "/router/presets", `{}`, 400},
		{"presets method", bridge.handleRouterPresets, http.MethodPut, "/router/presets", "", 405},
		{"webhooks no url", bridge.handleRouterWebhooks, http.MethodPost, "/router/webhooks", `{}`, 400},
		{"webhooks private url", bridge.handleRouterWebhooks, http.MethodPost, "/router/webhooks", `{"url":"http://127.0.0.1/hook"}`, 400},
		{"webhooks method", bridge.handleRouterWebhooks, http.MethodPut, "/router/webhooks", "", 405},
		{"batch method", bridge.handleBatchAPI, http.MethodGet, "/v1/batch", "", 405},

		{"logs method", bridge.handleRouterLogs, http.MethodPut, "/router/logs", "", 405},
		{"log level method", bridge.handleRouterLogsLevel, http.MethodPut, "/router/logs/level", "", 405},
		{"log level bad json", bridge.handleRouterLogsLevel, http.MethodPost, "/router/logs/level", "{", 400},
	}
	for _, tc := range cases {
		rec := serveHandler(tc.handler, tc.method, tc.path, tc.body)
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.status)
			continue
		}
		var reply struct {
			Error struct {
				Message, Type, Code string
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Error.Message == "" || reply.Error.Type == "" || reply.Error.Code == "" {
			t.Errorf("%s: reply is not {\"error\":{message,type,code}}: %q", tc.name, rec.Body.String())
		}
		if tc.status == http.StatusMethodNotAllowed && rec.Header().Get("Allow") == "" {
			t.Errorf("%s: 405 without an Allow header", tc.name)
		}
	}
}

func TestStreamHandlersWithoutFlushAnswerInTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.handleRouterLogsStream(noFlushWriter{rec}, httptest.NewRequest(http.MethodGet, "/router/logs/stream", nil))
	assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "streaming_unsupported")

	rec = httptest.NewRecorder()
	bridge.streamModelTestEvents(noFlushWriter{rec}, httptest.NewRequest(http.MethodGet, "/router/modeltest/x/events", nil), &ModelTestRun{})
	assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "streaming_unsupported")
}

func TestModelTestConflictUsesTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	modelTestMu.Lock()
	previous := modelTestActive
	modelTestActive = true
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		modelTestActive = previous
		modelTestMu.Unlock()
	})
	rec := serveHandler(bridge.handleRouterModelTest, http.MethodPost, "/router/modeltest", `{"models":["m"]}`)
	assertOpenAIErrorReply(t, rec, http.StatusConflict, "modeltest_busy")
}

// newResearchBridge serves chat completions from a local fake upstream and
// stays offline, so a research job makes no web search.
func newResearchBridge(t *testing.T, status int, body string) *Bridge {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(upstream.Close)
	return newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", OfflineMode: true, DefaultModel: "model-a"})
}

func finishedResearchJob(t *testing.T, bridge *Bridge) ResearchJob {
	t.Helper()
	job := &ResearchJob{ID: randID("res"), Query: "what is a QR code", Status: "running"}
	researchMu.Lock()
	researchJobs[job.ID] = job
	researchOrder = append(researchOrder, job.ID)
	researchMu.Unlock()
	bridge.runResearchJob(context.Background(), job, "")

	rec := serveHandler(bridge.handleRouterResearch, http.MethodGet, "/router/research/"+job.ID, "")
	var got ResearchJob
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("job status = %d %s", rec.Code, rec.Body.String())
	}
	return got
}

func TestResearchJobFailsWhenTheModelCallFails(t *testing.T) {
	bridge := newResearchBridge(t, http.StatusInternalServerError, `{"error":{"message":"model crashed","type":"server_error","code":"boom"}}`)
	got := finishedResearchJob(t, bridge)
	if got.Status != "failed" || got.FinishedAt == "" {
		t.Fatalf("job after a failed model call: status = %q, finished = %q", got.Status, got.FinishedAt)
	}
	if !strings.Contains(got.Error, "model crashed") || got.Report != "" {
		t.Fatalf("failed job: error = %q, report = %q; want the error and no report", got.Error, got.Report)
	}
}

func TestResearchJobCompletesWithTheModelAnswer(t *testing.T) {
	bridge := newResearchBridge(t, http.StatusOK, `{"id":"c1","choices":[{"message":{"role":"assistant","content":"the findings"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	got := finishedResearchJob(t, bridge)
	if got.Status != "completed" || got.Report != "the findings" || got.Error != "" {
		t.Fatalf("job = %+v", got)
	}
}

func TestJobListsAreCopiesNotLivePointers(t *testing.T) {
	job := &ResearchJob{ID: randID("res"), Query: "q", Status: "running"}
	researchMu.Lock()
	researchJobs[job.ID] = job
	researchOrder = append(researchOrder, job.ID)
	researchMu.Unlock()
	listed := snapshotResearchJobs()
	researchMu.Lock()
	job.Status = "completed"
	researchMu.Unlock()
	for _, entry := range listed {
		if entry.ID == job.ID && entry.Status != "running" {
			t.Fatal("the listed research job changed after it was listed")
		}
	}

	run := &ModelTestRun{ID: randID("mtest"), Status: "running", Results: []ModelTestResult{{Model: "m"}}}
	modelTestMu.Lock()
	modelTestRuns[run.ID] = run
	modelTestOrder = append(modelTestOrder, run.ID)
	modelTestMu.Unlock()
	runs := snapshotModelTestRuns()
	modelTestMu.Lock()
	run.Status = "completed"
	run.Results[0].Model = "changed"
	modelTestMu.Unlock()
	for _, entry := range runs {
		if entry.ID == run.ID && (entry.Status != "running" || entry.Results[0].Model != "m") {
			t.Fatal("the listed modeltest run changed after it was listed")
		}
	}
}
