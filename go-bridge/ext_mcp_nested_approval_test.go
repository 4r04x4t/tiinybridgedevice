package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// scriptedToolModel answers each chat request with the next reply of script
// and with a final answer once the script is used up.
func scriptedToolModel(t *testing.T, script []string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	next := 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reply := `{"choices":[{"message":{"content":"done"}}],"usage":{"total_tokens":2}}`
		if next < len(script) {
			reply = script[next]
		}
		next++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(model.Close)
	return model
}

func nestedToolCallReply(tool, args string) string {
	quoted, _ := json.Marshal(args)
	return `{"choices":[{"message":{"content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"` + tool + `","arguments":` + string(quoted) + `}}]}}],"usage":{"total_tokens":2}}`
}

// An approved durable job approves its own gated tools only. A nested
// agent_run starts a new agent whose gated external tool was never approved,
// so the external server must not be called.
func TestNestedAgentRunDoesNotInheritJobApproval(t *testing.T) {
	useIsolatedAgentJobs(t)
	fake := useFakeExtMCP(t, newFakeExtMCP())
	model := scriptedToolModel(t, []string{
		nestedToolCallReply("agent_run", `{"agent":"inner","task":"show the git status"}`),
		nestedToolCallReply("ext_pc__cmd_git_status", `{}`),
	})
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", OpenAIUpstream: model.URL + "/v1", DefaultModel: "m"})
	if bridge.agents == nil {
		bridge.agents = newAgentStore()
	}
	bridge.agents.Upsert(AgentDefinition{Name: "outer", Model: "m", Tools: []string{"agent_run"}, Approvals: []string{"agent_run"}, MaxSteps: 3})
	bridge.agents.Upsert(AgentDefinition{Name: "inner", Model: "m", Tools: []string{"ext_pc__cmd_git_status"}, MaxSteps: 3})

	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs", `{"agent":"outer","task":"run the inner agent"}`, "admin-token", lanTestRemoteAddr)
	var job AgentJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("create job: %d %s", rec.Code, rec.Body.String())
	}
	waitForJobStatus(t, job.ID, "waiting_approval")
	rec = authTestRequest(bridge, http.MethodPost, "/router/agents/jobs/"+job.ID+"/approve", "", "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	done := waitForJobStatus(t, job.ID, "completed")
	if fake.callCount() != 0 {
		t.Fatalf("ext calls = %d, want 0: the nested run used the outer approval", fake.callCount())
	}
	var nested string
	for _, step := range done.Steps {
		if step.Tool == "agent_run" {
			nested += step.Output
		}
	}
	if !strings.Contains(nested, "approval_required") {
		t.Fatalf("nested run output does not report approval_required: %q", nested)
	}
}
