package main

import (
	"context"
	"strings"
)

// AgentToolUnavailable names a tool of the agent's definition that one run
// could not use, and why. Without it a run that lost its web tools to the
// caller's route mode looks exactly like a run that chose not to use them.
type AgentToolUnavailable struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

const (
	maxUnavailableToolsReported = 32
	maxToolNameRecordBytes      = 64
)

const (
	toolReasonOffline       = "egress: the bridge runs in offline mode"
	toolReasonCallerLocal   = "egress: the caller is limited to the local route (set its route mode to auto or cloud)"
	toolReasonAgentLocal    = "egress: the agent's own egress setting is local"
	toolReasonNeedsApproval = "approval: this tool only runs inside a durable job that an admin approved"
	toolReasonNeedsAdmin    = "privilege: this tool needs the admin bridge token"
)

// agentToolsUnavailable lists the tools of def that a run in ctx cannot use.
// It only explains: executeAgentTool checks every call again and stays the
// authority. ctx and def must be the ones the run starts with, before the
// effective egress is written into them.
func (b *Bridge) agentToolsUnavailable(ctx context.Context, def AgentDefinition) []AgentToolUnavailable {
	var unavailable []AgentToolUnavailable
	seen := make(map[string]bool, len(def.Tools))
	for _, tool := range def.Tools {
		if seen[tool] || len(unavailable) >= maxUnavailableToolsReported {
			continue
		}
		seen[tool] = true
		if reason := b.agentToolUnavailableReason(ctx, def, tool); reason != "" {
			unavailable = append(unavailable, AgentToolUnavailable{Tool: limitString(tool, maxToolNameRecordBytes), Reason: reason})
		}
	}
	return unavailable
}

// agentToolUnavailableReason follows the order of the checks in
// executeAgentTool. tiiny_webapp_control is never reported: whether it needs
// the admin token depends on the arguments of the call.
func (b *Bridge) agentToolUnavailableReason(ctx context.Context, def AgentDefinition, tool string) string {
	privilege := agentPrivilegeFrom(ctx)
	switch {
	case agentEgressTools[tool] && b.effectiveEgress(ctx, def) == "local":
		return b.egressBlockReason(ctx)
	case toolNeedsApproval(def, tool) && !privilege.approved:
		return toolReasonNeedsApproval
	case agentEgressTools[tool] || tool == "tiiny_webapp_control":
		return ""
	case mcpToolNeedsAdmin(tool, nil) && !privilege.admin:
		return toolReasonNeedsAdmin
	}
	return ""
}

func (b *Bridge) egressBlockReason(ctx context.Context) string {
	switch {
	case b.cfg.OfflineMode:
		return toolReasonOffline
	case hasLocalEgress(ctx):
		return toolReasonCallerLocal
	}
	return toolReasonAgentLocal
}

// noteUnavailableTools puts the list into the trace and records it as the
// first step, one line per reason.
func noteUnavailableTools(trace *AgentRunTrace, unavailable []AgentToolUnavailable, onStep func(AgentStep)) {
	if len(unavailable) == 0 {
		return
	}
	trace.ToolsUnavailable = unavailable
	var reasons []string
	tools := map[string][]string{}
	for _, entry := range unavailable {
		if _, known := tools[entry.Reason]; !known {
			reasons = append(reasons, entry.Reason)
		}
		tools[entry.Reason] = append(tools[entry.Reason], entry.Tool)
	}
	lines := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		lines = append(lines, strings.Join(tools[reason], ", ")+": "+reason)
	}
	recordAgentStep(trace, AgentStep{Kind: "notice", Output: "tools unavailable in this run:\n" + strings.Join(lines, "\n")}, onStep)
}

// addToolsUnavailable adds the list to a reply that is not the trace itself.
func addToolsUnavailable(reply map[string]any, trace *AgentRunTrace) map[string]any {
	if len(trace.ToolsUnavailable) > 0 {
		reply["tools_unavailable"] = trace.ToolsUnavailable
	}
	return reply
}
