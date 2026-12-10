package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestModelTestDeleteKeepsAFinishedStatus(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for _, status := range []string{"completed", "failed", "canceled"} {
		run := &ModelTestRun{ID: "mtest_finished_" + status, Status: status}
		putModelTestRun(t, run)
		rec := httptest.NewRecorder()
		bridge.handleRouterModelTest(rec, lanTestRequest(http.MethodDelete, "/router/modeltest/"+run.ID, nil))
		assertOpenAIErrorReply(t, rec, http.StatusConflict, "modeltest_finished")
		modelTestMu.Lock()
		got := run.Status
		modelTestMu.Unlock()
		if got != status {
			t.Fatalf("status after DELETE = %q, want %q kept", got, status)
		}
	}
}

func TestModelTestDeleteCancelsARunningRun(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	canceled := false
	run := &ModelTestRun{ID: "mtest_running_cancel", Status: "running", cancel: func() { canceled = true }}
	putModelTestRun(t, run)
	rec := httptest.NewRecorder()
	bridge.handleRouterModelTest(rec, lanTestRequest(http.MethodDelete, "/router/modeltest/"+run.ID, nil))
	var reply map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	if rec.Code != http.StatusOK || reply["status"] != "canceled" || !canceled {
		t.Fatalf("DELETE = %d %s canceled=%v; want 200 canceled", rec.Code, rec.Body.String(), canceled)
	}
}
