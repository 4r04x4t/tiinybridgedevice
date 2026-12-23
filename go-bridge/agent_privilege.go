package main

import (
	"context"
	"net/http"
	"strings"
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

// withoutJobApproval drops the job approval for a nested agent run. An admin
// approves the gated tools of one job's own agent; a nested agent_run starts
// another agent whose gated tools nobody approved. Admin is kept.
func withoutJobApproval(ctx context.Context) context.Context {
	privilege := agentPrivilegeFrom(ctx)
	if !privilege.approved {
		return ctx
	}
	privilege.approved = false
	return withAgentPrivilege(ctx, privilege)
}

type agentAdminWithheldKey struct{}

// withoutAgentAdmin marks a context that acts on behalf of someone who is not
// an admin, such as a Telegram user without admin rights whose in-process
// request carries the admin token. No run started from it gains admin
// privilege.
func withoutAgentAdmin(ctx context.Context) context.Context {
	return context.WithValue(ctx, agentAdminWithheldKey{}, true)
}

// withAgentAdmin marks a context that does not come from an HTTP request but
// from a channel that is already admin-only (durable jobs, the whitelisted
// Telegram bot, local stdio MCP).
// A context marked by withoutAgentAdmin is returned unchanged.
func withAgentAdmin(ctx context.Context) context.Context {
	if withheld, _ := ctx.Value(agentAdminWithheldKey{}).(bool); withheld {
		return ctx
	}
	privilege := agentPrivilegeFrom(ctx)
	privilege.admin = true
	return withAgentPrivilege(ctx, privilege)
}

// markAgentPrivilege records on the request context whether the caller is an
// admin (see callerIsAdmin) and whether it is pinned to the local route.
func (b *Bridge) markAgentPrivilege(r *http.Request) {
	if b.requestWantsLocalEgress(r) {
		*r = *r.WithContext(withLocalEgress(r.Context()))
	}
	if !b.callerIsAdmin(r) {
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

type agentEgressKey struct{}

// withLocalEgress marks a run, and every run nested in it, as local-only: no
// tool may reach the network, whatever the nested agent's own policy says.
func withLocalEgress(ctx context.Context) context.Context {
	return context.WithValue(ctx, agentEgressKey{}, true)
}

func hasLocalEgress(ctx context.Context) bool {
	local, _ := ctx.Value(agentEgressKey{}).(bool)
	return local
}

// requestWantsLocalEgress reports whether the request is pinned to the local
// route: by its own X-EGRESS header or by the client's route mode. It is read
// at authentication time because the agent routes (/mcp, /a2a, /router/agents)
// are dispatched before enforceLocalEgress sets that header.
func (b *Bridge) requestWantsLocalEgress(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-EGRESS")), "local") {
		return true
	}
	return b.routes != nil && b.routes.Get(b.clientTokenName(r)).Mode == routeModeLocal
}

// routesToCloud reports whether route mode "cloud" sends r to a cloud
// provider: a request pinned to the local route never goes there, whatever
// the client's route mode says.
func (b *Bridge) routesToCloud(r *http.Request) bool {
	return !b.requestWantsLocalEgress(r) && b.routes.Get(b.clientTokenName(r)).Mode == routeModeCloud
}

// carryLocalEgress pins an in-process request made for ctx to the local route
// when ctx is. Such a request may act as another client than the outer one,
// whose own route mode may be cloud.
func carryLocalEgress(ctx context.Context, req *http.Request) {
	if hasLocalEgress(ctx) {
		req.Header.Set("X-EGRESS", "local")
	}
}

// agentEgressTools are the agent tools that reach the network.
var agentEgressTools = map[string]bool{"web_search": true, "web_fetch": true, "http_request": true}

// agentToolIsEgress: the web tools, and every external tool that is not on
// the LAN (a public MCP server, or a name the provider does not know).
func agentToolIsEgress(name string) bool {
	if agentEgressTools[name] {
		return true
	}
	if !isExtMCPToolName(name) {
		return false
	}
	def, _ := extMCP.Lookup(name)
	return !def.LAN
}

// effectiveEgress is the strictest of the global --offline mode, the policy
// of the request or parent run carried in ctx, and the agent's own setting.
func (b *Bridge) effectiveEgress(ctx context.Context, def AgentDefinition) string {
	if b.cfg.OfflineMode || hasLocalEgress(ctx) || strings.EqualFold(def.Egress, "local") {
		return "local"
	}
	return def.Egress
}
