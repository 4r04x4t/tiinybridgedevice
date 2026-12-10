package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// isolateResearchJobs gives the test an empty research job table and puts the
// previous one back afterwards.
func isolateResearchJobs(t *testing.T) {
	t.Helper()
	researchMu.Lock()
	savedJobs, savedOrder := researchJobs, researchOrder
	researchJobs, researchOrder = map[string]*ResearchJob{}, nil
	researchMu.Unlock()
	t.Cleanup(func() {
		researchMu.Lock()
		researchJobs, researchOrder = savedJobs, savedOrder
		researchMu.Unlock()
	})
}

// newBlockingResearchBridge answers chat calls only once release is closed,
// so research jobs stay running until then.
func newBlockingResearchBridge(t *testing.T) (*Bridge, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"done"}}]}`))
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() { closeOnce(release) })
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", OfflineMode: true, DefaultModel: "model-a"})
	return bridge, release
}

func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func postResearch(bridge *Bridge) *httptest.ResponseRecorder {
	return serveHandler(bridge.handleRouterResearch, http.MethodPost, "/router/research", `{"query":"local systems"}`)
}

func waitResearchJobsDone(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		researchMu.Lock()
		running := researchRunning
		researchMu.Unlock()
		if running == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("research jobs did not finish")
}

func TestResearchJobsAreConcurrencyBounded(t *testing.T) {
	isolateResearchJobs(t)
	bridge, release := newBlockingResearchBridge(t)
	for i := 0; i < maxRunningResearchJobs; i++ {
		if rec := postResearch(bridge); rec.Code != http.StatusAccepted {
			t.Fatalf("job %d: status = %d %s, want 202", i, rec.Code, rec.Body.String())
		}
	}
	rec := postResearch(bridge)
	assertOpenAIErrorReply(t, rec, http.StatusTooManyRequests, "research_busy")
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 research_busy without Retry-After")
	}
	closeOnce(release)
	waitResearchJobsDone(t)
	if rec := postResearch(bridge); rec.Code != http.StatusAccepted {
		t.Fatalf("after the running jobs finished: status = %d %s, want 202", rec.Code, rec.Body.String())
	}
	waitResearchJobsDone(t)
}

func TestResearchJobTableNeverEvictsARunningJob(t *testing.T) {
	isolateResearchJobs(t)
	bridge, release := newBlockingResearchBridge(t)
	closeOnce(release)
	researchMu.Lock()
	researchJobs["res_old_running"] = &ResearchJob{ID: "res_old_running", Status: "running"}
	researchOrder = append(researchOrder, "res_old_running")
	for _, id := range []string{"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9"} {
		researchJobs[id] = &ResearchJob{ID: id, Status: "completed"}
		researchOrder = append(researchOrder, id)
	}
	researchMu.Unlock()
	rec := postResearch(bridge)
	var accepted ResearchJob
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	waitResearchJobsDone(t)
	researchMu.Lock()
	_, keptRunning := researchJobs["res_old_running"]
	_, keptOldestFinished := researchJobs["f1"]
	total := len(researchJobs)
	researchMu.Unlock()
	if rec.Code != http.StatusAccepted || !keptRunning || keptOldestFinished || total != 10 {
		t.Fatalf("status=%d keptRunning=%v keptOldestFinished=%v total=%d; want the oldest finished job evicted", rec.Code, keptRunning, keptOldestFinished, total)
	}
}
