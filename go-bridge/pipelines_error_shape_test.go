package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// /router/pipelines answers every error in the OpenAI shape, and 405 names
// the allowed methods.
func TestRouterPipelinesErrorsUseTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	steps := make([]string, 7)
	for i := range steps {
		steps[i] = `{"kind":"llm","prompt":"x"}`
	}
	cases := []struct {
		name   string
		method string
		body   string
		status int
		code   string
	}{
		{"bad json", http.MethodPost, `{bad`, http.StatusBadRequest, "invalid_json"},
		{"no steps", http.MethodPost, `{"input":"x"}`, http.StatusBadRequest, "pipeline_steps_required"},
		{"unknown name", http.MethodPost, `{"name":"no-such-pipeline"}`, http.StatusBadRequest, "pipeline_steps_required"},
		{"too many steps", http.MethodPost, `{"steps":[` + strings.Join(steps, ",") + `]}`, http.StatusBadRequest, "too_many_steps"},
		{"method", http.MethodDelete, "", http.StatusMethodNotAllowed, "method_not_allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			bridge.handleRouterPipelines(rec, lanTestRequest(tc.method, "/router/pipelines", strings.NewReader(tc.body)))

			assertOpenAIErrorReply(t, rec, tc.status, tc.code)
			if tc.status == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != "GET, POST" {
				t.Fatalf("Allow = %q, want %q", rec.Header().Get("Allow"), "GET, POST")
			}
		})
	}
}

// A failed step answers 502 in the OpenAI shape and keeps the steps that ran
// in a "steps" field next to the error.
func TestRouterPipelinesFailedStepUsesTheOpenAIShape(t *testing.T) {
	var chats atomic.Int32
	bridge := newTelegramMediaBridge(t, vaultQueryDevice(http.StatusOK, `{"answer":"notes"}`, &chats))
	body := `{"input":"q","steps":[{"kind":"vault","prompt":"{{input}}"},{"kind":"nope"}]}`
	rec := httptest.NewRecorder()

	bridge.handleRouterPipelines(rec, lanTestRequest(http.MethodPost, "/router/pipelines", strings.NewReader(body)))

	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "pipeline_step_failed")
	var reply struct {
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || len(reply.Steps) != 1 || reply.Steps[0]["output"] != "notes" {
		t.Fatalf("steps = %v (%v), want the vault step that ran: %s", reply.Steps, err, rec.Body.String())
	}
}
