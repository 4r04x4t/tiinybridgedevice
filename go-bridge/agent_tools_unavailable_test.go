package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const unavailableLAN = "192.168.1.71:40000"

type unavailableReply struct {
	Status           string                 `json:"status"`
	Steps            []AgentStep            `json:"steps"`
	ToolsUnavailable []AgentToolUnavailable `json:"tools_unavailable"`
}

func unavailableReason(list []AgentToolUnavailable, tool string) string {
	for _, entry := range list {
		if entry.Tool == tool {
			return entry.Reason
		}
	}
	return ""
}

func newUnavailableToolsBridge(t *testing.T, replies ...string) *Bridge {
	t.Helper()
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}, replies...)
	bridge.agents.Upsert(AgentDefinition{Name: "mixed", Model: "m", Egress: "web", MaxSteps: 2,
		Tools: []string{"web_search", "tiiny_stats", "route_set"}, Approvals: []string{"tiiny_stats"}})
	bridge.agents.Upsert(AgentDefinition{Name: "plain", Model: "m", Tools: []string{"tiiny_health"}, MaxSteps: 2})
	return bridge
}

func TestRunReportsToolsRemovedByTheEgressRule(t *testing.T) {
	bridge := newUnavailableToolsBridge(t)
	// The admin's own client is in local route mode like every other client.
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/web/run", `{"task":"look it up"}`, "admin-token", unavailableLAN)
	var reply unavailableReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("run = %d %s", rec.Code, rec.Body.String())
	}
	if reply.Status != "completed" {
		t.Fatalf("status = %q", reply.Status)
	}
	for _, tool := range []string{"web_search", "web_fetch"} {
		if reason := unavailableReason(reply.ToolsUnavailable, tool); !strings.Contains(reason, "local") {
			t.Fatalf("tools_unavailable does not explain why %s is missing: %+v", tool, reply.ToolsUnavailable)
		}
	}
	if len(reply.Steps) == 0 || reply.Steps[0].Kind != "notice" ||
		!strings.Contains(reply.Steps[0].Output, "web_search") || !strings.Contains(reply.Steps[0].Output, "web_fetch") {
		t.Fatalf("the first step of the trace does not name the removed tools: %+v", reply.Steps)
	}
}

func TestRunReportsToolsRemovedByThePrivilegeRule(t *testing.T) {
	bridge := newUnavailableToolsBridge(t)
	if _, err := bridge.routes.Set("codex", "auto", ""); err != nil {
		t.Fatal(err)
	}
	body := `{"model":"tiiny-agent:mixed","messages":[{"role":"user","content":"hello"}]}`
	rec := authTestRequest(bridge, http.MethodPost, "/v1/chat/completions", body, "client-token", unavailableLAN)
	var reply unavailableReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("chat = %d %s", rec.Code, rec.Body.String())
	}
	if reason := unavailableReason(reply.ToolsUnavailable, "route_set"); !strings.Contains(reason, "admin") {
		t.Fatalf("route_set is not reported as admin-only: %+v", reply.ToolsUnavailable)
	}
	if reason := unavailableReason(reply.ToolsUnavailable, "tiiny_stats"); !strings.Contains(reason, "approv") {
		t.Fatalf("tiiny_stats is not reported as approval-gated: %+v", reply.ToolsUnavailable)
	}
	if reason := unavailableReason(reply.ToolsUnavailable, "web_search"); reason != "" {
		t.Fatalf("web_search is reported although the client's route is auto: %q", reason)
	}
}

func TestRunWithAllItsToolsReportsNothing(t *testing.T) {
	bridge := newUnavailableToolsBridge(t)
	rec := authTestRequest(bridge, http.MethodPost, "/router/agents/plain/run", `{"task":"check"}`, "admin-token", unavailableLAN)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "tools_unavailable") || strings.Contains(rec.Body.String(), `"notice"`) {
		t.Fatalf("a run that kept all its tools reports removed tools: %d %s", rec.Code, rec.Body.String())
	}
}

func TestEveryRunEndpointCarriesTheUnavailableTools(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge := newUnavailableToolsBridge(t)
	admin := func(method, path, body string) string {
		rec := authTestRequest(bridge, method, path, body, "admin-token", unavailableLAN)
		if rec.Code >= 300 {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	replies := map[string]string{
		"a2a":  admin(http.MethodPost, "/a2a/tasks", `{"agent":"web","task":"look it up"}`),
		"chat": admin(http.MethodPost, "/v1/chat/completions", `{"model":"tiiny-agent:web","messages":[{"role":"user","content":"look it up"}]}`),
		"mcp":  mcpResultText(t, callMCPTool(t, bridge, "admin-token", "agent_run", map[string]any{"agent": "web", "task": "look it up"})),
		"runs": admin(http.MethodGet, "/router/agents/runs", ""),
	}
	job := bridge.startDurableAgentJob(withLocalEgress(withAgentAdmin(context.Background())), "web", "look it up", "")
	waitForJobEnd(t, job)
	replies["job"] = admin(http.MethodGet, "/router/agents/jobs/"+job.ID, "")
	for endpoint, body := range replies {
		var reply unavailableReply
		if strings.Contains(body, `"runs"`) {
			var list struct {
				Runs []unavailableReply `json:"runs"`
			}
			_ = json.Unmarshal([]byte(body), &list)
			if len(list.Runs) > 0 {
				reply = list.Runs[0]
			}
		} else if err := json.Unmarshal([]byte(body), &reply); err != nil {
			t.Fatalf("%s reply is not JSON: %s", endpoint, body)
		}
		if unavailableReason(reply.ToolsUnavailable, "web_search") == "" {
			t.Fatalf("the %s reply has no tools_unavailable entry for web_search: %s", endpoint, body)
		}
	}
}

func TestUnavailableToolListIsBounded(t *testing.T) {
	bridge := newUnavailableToolsBridge(t)
	tools := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		tools = append(tools, "web_search")
	}
	bridge.agents.Upsert(AgentDefinition{Name: "many", Model: "m", Egress: "local", Tools: tools})
	trace, _ := bridge.runAgentLoop(withAgentAdmin(context.Background()), "many", "go", "", "", nil)
	if len(trace.ToolsUnavailable) != 1 {
		t.Fatalf("a repeated tool is listed %d times", len(trace.ToolsUnavailable))
	}
	if reason := trace.ToolsUnavailable[0].Reason; !strings.Contains(reason, "egress") {
		t.Fatalf("reason = %q, want the agent's own egress setting", reason)
	}
}

func TestStreamedRunCarriesTheNoticeWithoutHidingAFailure(t *testing.T) {
	localWeb := AgentDefinition{Name: "localweb", Model: "m", Egress: "local", Tools: []string{"web_search"}}
	body := `{"model":"tiiny-agent:localweb","stream":true,"messages":[{"role":"user","content":"hi"}]}`

	bridge := newUnavailableToolsBridge(t, contentReply("the answer"))
	bridge.agents.Upsert(localWeb)
	rec := postAgentChat(bridge, "localweb", body)
	stream := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(stream, "[notice] tools unavailable") || !strings.Contains(stream, "the answer") {
		t.Fatalf("stream = %d %s", rec.Code, stream)
	}
	if !strings.Contains(stream, `"tools_unavailable":[{"tool":"web_search"`) || !strings.HasSuffix(strings.TrimSpace(stream), "data: [DONE]") {
		t.Fatalf("the final chunk does not carry the list: %s", stream)
	}

	// A run that fails before the model said anything must still answer with
	// an HTTP error: the notice alone does not start the stream.
	down := newRouteTestBridge(t, Config{})
	down.agents.Upsert(localWeb)
	rec = postAgentChat(down, "localweb", body)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "agent_run_failed") {
		t.Fatalf("a failed streamed run = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAnthropicFormatRunCarriesTheUnavailableTools(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{}) // open mode: the helper sends no token
	bridge.agents.Upsert(AgentDefinition{Name: "localweb", Model: "m", Egress: "local", Tools: []string{"web_search"}})
	rec := postAnthropicAgentChat(bridge, `{"model":"tiiny-agent:localweb","messages":[{"role":"user","content":"hi"}]}`)
	var reply unavailableReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("anthropic agent chat = %d %s", rec.Code, rec.Body.String())
	}
	if unavailableReason(reply.ToolsUnavailable, "web_search") == "" {
		t.Fatalf("the Anthropic-format reply has no tools_unavailable entry: %s", rec.Body.String())
	}
}
