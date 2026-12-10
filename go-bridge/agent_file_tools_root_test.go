package main

import (
	"context"
	"strings"
	"testing"
)

const fileToolsLine = "file tools are unavailable: set TIINY_MCP_ROOT"

func runBuiltinAsAdmin(t *testing.T, agent string) (*AgentRunTrace, *scriptedModel) {
	t.Helper()
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"}, contentReply("the model's own answer"))
	trace, err := bridge.runAgentLoop(withAgentAdmin(context.Background()), agent, "classify docs/report.txt", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return trace, model
}

func TestFileAgentsSayWhenTheyHaveNoRoot(t *testing.T) {
	for _, root := range []string{"", "/"} {
		t.Setenv("TIINY_MCP_ROOT", root)
		for agent, tool := range map[string]string{"inbox": "local_extract", "code-review": "local_summarize_file", "security-triage": "local_extract"} {
			trace, model := runBuiltinAsAdmin(t, agent)
			if got := unavailableReason(trace.ToolsUnavailable, tool); got != fileToolsLine {
				t.Fatalf("root %q, %s: %s is not reported as unavailable: %+v", root, agent, tool, trace.ToolsUnavailable)
			}
			if len(trace.Steps) == 0 || trace.Steps[0].Kind != "notice" || !strings.Contains(trace.Steps[0].Output, fileToolsLine) {
				t.Fatalf("root %q, %s: the trace does not start with the notice: %+v", root, agent, trace.Steps)
			}
			if !strings.HasPrefix(trace.Result, fileToolsLine+"\n") || !strings.Contains(trace.Result, "the model's own answer") {
				t.Fatalf("root %q, %s: the answer does not say that the file tools are missing: %q", root, agent, trace.Result)
			}
			if !strings.Contains(model.requestBodies(), "TIINY_MCP_ROOT") {
				t.Fatalf("root %q, %s: the model was not told that it cannot read files", root, agent)
			}
		}
	}
}

func TestFileAgentsWithARootRunUnchanged(t *testing.T) {
	t.Setenv("TIINY_MCP_ROOT", t.TempDir())
	trace, model := runBuiltinAsAdmin(t, "inbox")
	if len(trace.ToolsUnavailable) != 0 || trace.Result != "the model's own answer" {
		t.Fatalf("a run with a usable root was changed: %+v %q", trace.ToolsUnavailable, trace.Result)
	}
	if strings.Contains(model.requestBodies(), "TIINY_MCP_ROOT") {
		t.Fatal("the model was told that file tools are missing although the root is set")
	}
}

func TestAgentsWithoutFileToolsNeedNoRoot(t *testing.T) {
	t.Setenv("TIINY_MCP_ROOT", "")
	trace, _ := runBuiltinAsAdmin(t, "briefing")
	if len(trace.ToolsUnavailable) != 0 || strings.Contains(trace.Result, fileToolsLine) {
		t.Fatalf("an agent without file tools reports a missing root: %+v %q", trace.ToolsUnavailable, trace.Result)
	}
}

func TestMissingRootDirectoryIsNotUsable(t *testing.T) {
	t.Setenv("TIINY_MCP_ROOT", t.TempDir()+"/does-not-exist")
	trace, _ := runBuiltinAsAdmin(t, "inbox")
	if got := unavailableReason(trace.ToolsUnavailable, "local_summarize_file"); got != fileToolsLine {
		t.Fatalf("a root that does not exist counts as usable: %+v", trace.ToolsUnavailable)
	}
}
