package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// putModelTestRun registers run for the length of the test.
func putModelTestRun(t *testing.T, run *ModelTestRun) {
	t.Helper()
	modelTestMu.Lock()
	modelTestRuns[run.ID] = run
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		delete(modelTestRuns, run.ID)
		modelTestMu.Unlock()
	})
}

func TestModelTestRegressionWithoutBaselineUsesTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	putModelTestRun(t, &ModelTestRun{ID: "mtest_regression_shape", Status: "completed"})
	rec := httptest.NewRecorder()
	bridge.handleRouterModelTest(rec, lanTestRequest(http.MethodGet, "/router/modeltest/mtest_regression_shape?format=regression&baseline=missing", nil))
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "baseline_not_found")
}

func TestModelTestRerunWhileBusyUsesTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	putModelTestRun(t, &ModelTestRun{ID: "mtest_rerun_shape", Status: "completed", Models: []string{"m"}})
	modelTestMu.Lock()
	previous := modelTestActive
	modelTestActive = true
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		modelTestActive = previous
		modelTestMu.Unlock()
	})
	rec := httptest.NewRecorder()
	bridge.handleRouterModelTest(rec, lanTestRequest(http.MethodPost, "/router/modeltest/mtest_rerun_shape/rerun", nil))
	assertOpenAIErrorReply(t, rec, http.StatusConflict, "modeltest_busy")
}
