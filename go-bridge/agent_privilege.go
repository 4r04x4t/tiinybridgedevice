package main

import (
	"context"
	"net/http"
)

// agentPrivilege travels in the context of an agent run and is checked at
// every tool call. Checking only at the entry point is not enough: the same
// agent loop is reachable through /a2a/tasks, the "tiiny-agent:" model name,
// triggers, patterns, durable jobs, MCP and Telegram.
type agentPrivilege struct {
	// admin: the run was started with the admin bridge token (or by a
	// trusted local channel), so admin-only tools may be called.
	admin bool
	// approved: the run is a durable job that an admin approved, so tools
	// listed in the agent's approvals may be called.
	approved bool
}

type agentPrivilegeKey struct{}

func withAgentPrivilege(ctx context.Context, privilege agentPrivilege) context.Context {
	return context.WithValue(ctx, agentPrivilegeKey{}, privilege)
}

func agentPrivilegeFrom(ctx context.Context) agentPrivilege {
	privilege, _ := ctx.Value(agentPrivilegeKey{}).(agentPrivilege)
	return privilege
}

// withAgentAdmin marks a context that does not come from an HTTP request but
// from a channel that is already admin-only (durable jobs, the whitelisted
// Telegram bot, local stdio MCP).
func withAgentAdmin(ctx context.Context) context.Context {
	privilege := agentPrivilegeFrom(ctx)
	privilege.admin = true
	return withAgentPrivilege(ctx, privilege)
}

// markAgentPrivilege records on the request context whether the caller is an
// admin. With no credentials configured at all the bridge is in open mode,
// where every route is already unrestricted.
func (b *Bridge) markAgentPrivilege(r *http.Request) {
	openMode := b.cfg.BridgeToken == "" && b.cfg.ClientTokens == "" && b.cfg.KioskToken == ""
	if !openMode && !b.isAdminRequest(r) {
		return
	}
	*r = *r.WithContext(withAgentAdmin(r.Context()))
}

// agentToolDenial returns the reason a tool call must be refused for this
// run, or "" when it may proceed.
func agentToolDenial(ctx context.Context, def AgentDefinition, name string, args map[string]any) string {
	privilege := agentPrivilegeFrom(ctx)
	if mcpToolNeedsAdmin(name, args) && !privilege.admin {
		return "permission_error: this tool needs the admin bridge token; the run was started without it"
	}
	if toolNeedsApproval(def, name) && !privilege.approved {
		return "approval_required: this tool only runs inside a durable job that an admin approved"
	}
	return ""
}
