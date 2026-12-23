package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// patternReplyWithFailingAgents runs a pattern on a device that answers 500
// to every model call whose prompt contains failOn, and "done" to the others.
func patternReplyWithFailingAgents(t *testing.T, pattern, failOn string) *httptest.ResponseRecorder {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(raw), failOn) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"npu crashed","type":"server_error","code":"npu"}}`))
			return
		}
		_, _ = w.Write([]byte(contentReply("done")))
	}))
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1", DefaultModel: "m", BridgeToken: "admin-token"})
	return authTestRequest(bridge, http.MethodPost, "/router/agents/pattern", `{"pattern":"`+pattern+`","task":"check it"}`, "admin-token", lanTestRemoteAddr)
}

// Without the reviewer or the judge a pattern has no final answer: like a
// single agent run in a chat it answers 502, not 200 with an empty answer.
func TestPatternWithoutAFinalAnswerIsAnError(t *testing.T) {
	for pattern, lastPrompt := range map[string]string{
		"planner_worker_reviewer": "Verify and produce the final answer",
		"debate_verify":           "Judge which is more accurate",
	} {
		for name, failOn := range map[string]string{"every step fails": "messages", "only the last step fails": lastPrompt} {
			t.Run(pattern+"/"+name, func(t *testing.T) {
				rec := patternReplyWithFailingAgents(t, pattern, failOn)
				assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "agent_run_failed")
				if !strings.Contains(rec.Body.String(), "npu crashed") {
					t.Fatalf("the error does not say why the run failed: %s", rec.Body.String())
				}
			})
		}
	}
}

// When an earlier step fails, the last one still answers, but from less than
// it should have had: the reply names the failed step and its error.
func TestPatternNamesTheStepsThatFailed(t *testing.T) {
	for _, tc := range []struct{ pattern, failOn, step, agent string }{
		{"planner_worker_reviewer", "Split this task", "planner", "briefing"},
		{"debate_verify", "Perform thorough multi-step research", "answer_a", "research"},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			rec := patternReplyWithFailingAgents(t, tc.pattern, tc.failOn)
			var reply struct {
				FinalAnswer string             `json:"final_answer"`
				StepErrors  []PatternStepError `json:"step_errors"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK || !strings.HasSuffix(reply.FinalAnswer, "done") {
				t.Fatalf("reply = %d %s", rec.Code, rec.Body.String())
			}
			if len(reply.StepErrors) == 0 || reply.StepErrors[0].Step != tc.step || reply.StepErrors[0].Agent != tc.agent || !strings.Contains(reply.StepErrors[0].Error, "npu crashed") {
				t.Fatalf("step_errors = %+v, want %s first", reply.StepErrors, tc.step)
			}
		})
	}
}
