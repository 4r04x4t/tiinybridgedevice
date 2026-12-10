package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

type patternReply struct {
	Pattern          string                        `json:"pattern"`
	ToolsUnavailable []PatternStepToolsUnavailable `json:"tools_unavailable"`
}

func runPatternRoute(t *testing.T, bridge *Bridge, pattern string) patternReply {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/pattern", `{"pattern":"`+pattern+`","task":"check it"}`, "admin-token", unavailableLAN)
	var reply patternReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", pattern, rec.Code, rec.Body.String())
	}
	return reply
}

func patternStepReason(reply patternReply, step, agent, tool string) string {
	for _, entry := range reply.ToolsUnavailable {
		if entry.Step == step && entry.Agent == agent {
			return unavailableReason(entry.Tools, tool)
		}
	}
	return ""
}

// Each step of a pattern runs its own agent; the reply says, per step, which
// tools that agent could not use, as a single run does.
func TestPatternRepliesListUnavailableToolsPerStep(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	// The admin's client is in local route mode, so research has no web tools;
	// without TIINY_MCP_ROOT the file tools of inbox and code-review are gone.
	debate := runPatternRoute(t, bridge, "debate_verify")
	for _, step := range []string{"answer_a", "answer_b"} {
		if patternStepReason(debate, step, "research", "web_search") == "" {
			t.Fatalf("debate_verify does not report the missing web tools of %s: %+v", step, debate.ToolsUnavailable)
		}
	}
	if patternStepReason(debate, "judge", "code-review", "local_summarize_file") == "" {
		t.Fatalf("debate_verify does not report the judge's missing file tools: %+v", debate.ToolsUnavailable)
	}

	pwr := runPatternRoute(t, bridge, "planner_worker_reviewer")
	if patternStepReason(pwr, "worker_1", "inbox", "local_extract") == "" {
		t.Fatalf("planner_worker_reviewer does not report the worker's missing tools: %+v", pwr.ToolsUnavailable)
	}
	if patternStepReason(pwr, "reviewer", "code-review", "local_summarize_file") == "" {
		t.Fatalf("planner_worker_reviewer does not report the reviewer's missing tools: %+v", pwr.ToolsUnavailable)
	}
	for _, entry := range pwr.ToolsUnavailable {
		if len(entry.Tools) == 0 {
			t.Fatalf("a step without unavailable tools is listed: %+v", entry)
		}
	}
}
