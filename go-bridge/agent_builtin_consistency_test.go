package main

import (
	"context"
	"strings"
	"testing"
)

// An approval for a tool the agent does not have unlocks nothing, while it
// still parks every durable run of that agent in waiting_approval.
func TestBuiltinAgentApprovalsNameToolsTheAgentHas(t *testing.T) {
	store := newAgentStore()
	for _, def := range store.List() {
		if !def.Builtin {
			continue
		}
		tools := map[string]bool{}
		for _, tool := range def.Tools {
			tools[tool] = true
		}
		for _, gated := range def.Approvals {
			if !tools[gated] {
				t.Errorf("built-in agent %q asks approval for %q but does not list it in its tools", def.Name, gated)
			}
		}
	}
}

func TestOpsAgentRunsModelControlOnlyAfterApproval(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	ops, ok := bridge.agents.Get("ops")
	if !ok {
		t.Fatal("the built-in ops agent is missing")
	}
	const call = `{"action":"interrupt_all"}`
	admin := withAgentAdmin(context.Background())
	if out := bridge.executeAgentTool(admin, ops, "tiiny_model_control", call); !strings.Contains(out, "approval_required") {
		t.Fatalf("ops ran tiiny_model_control without an approved job: %s", out)
	}
	approved := withAgentPrivilege(context.Background(), agentPrivilege{admin: true, approved: true})
	out := bridge.executeAgentTool(approved, ops, "tiiny_model_control", call)
	if strings.Contains(out, "not permitted") || strings.Contains(out, "approval_required") {
		t.Fatalf("the approval did not unlock tiiny_model_control for ops: %s", out)
	}
}
