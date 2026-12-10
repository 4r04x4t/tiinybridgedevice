package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// registerExtMCPFlag adds --ext-mcp, whose default comes from TIINY_EXT_MCP.
// The value is checked by newBridge, so a typo stops the start.
func registerExtMCPFlag(fs *flag.FlagSet, cfg *Config) {
	fs.StringVar(&cfg.ExtMCP, "ext-mcp", envOr("TIINY_EXT_MCP", "off"),
		"External MCP servers re-exported on /mcp as ext_<server>__<tool>: off | lan | public | all")
}

// checkExtMCPSetting refuses a start with a bad TIINY_EXT_MCP value, and with
// external MCP on but no bridge token: in open mode every /mcp caller is an
// admin, so any LAN client could call every external tool.
func checkExtMCPSetting(cfg Config) error {
	mode, err := parseExtMCPMode(cfg.ExtMCP)
	if err != nil {
		return err
	}
	if mode != extMCPOff && strings.TrimSpace(cfg.BridgeToken) == "" {
		return errors.New("TIINY_EXT_MCP needs BRIDGE_AUTH_TOKEN: without a bridge token every /mcp caller is an admin and could call every external tool; set the token or TIINY_EXT_MCP=off")
	}
	return nil
}

// startExtMCP loads the external MCP registry once at start. A failure only
// leaves the feature off; the message carries no token.
func (b *Bridge) startExtMCP() {
	mode, err := parseExtMCPMode(b.cfg.ExtMCP)
	if err != nil {
		mode = extMCPOff
	}
	extDeviceHosts = b.extMCPDeviceHosts
	if err := extMCPConfigure(mode, strings.Join(b.extMCPDeviceHosts(), ",")); err != nil {
		log.Printf("[ext-mcp] external MCP servers stay off: %v", err)
	}
}

// extMCPDeviceHosts lists every current address of the Tiiny: the USB and
// Wi-Fi addresses (also in a Wi-Fi-only setup) and the active device URL.
// None of them may be registered or dialled as an external MCP server.
func (b *Bridge) extMCPDeviceHosts() []string {
	b.state.mu.RLock()
	hosts := []string{b.cfg.DeviceIP, b.cfg.WifiIP}
	for _, u := range []*url.URL{b.deviceURL, b.wifiURL} {
		if u != nil {
			hosts = append(hosts, u.Hostname())
		}
	}
	b.state.mu.RUnlock()
	if active := b.activeDeviceURL(); active != nil {
		hosts = append(hosts, active.Hostname())
	}
	out := hosts[:0]
	for _, host := range hosts {
		if host = strings.TrimSpace(host); host != "" {
			out = append(out, host)
		}
	}
	return out
}

// maxExtToolOutputBytes is how much of one external tool result a /mcp
// caller gets; the agent path uses the smaller agent cap.
const maxExtToolOutputBytes = 32 << 10

// extToolStateReasons say why a known external tool cannot run now. The same
// texts appear in an agent run's tools_unavailable list.
var extToolStateReasons = map[extToolState]string{
	extToolUnknown:    "ext: tool is not registered or not pinned",
	extToolOff:        "ext: external MCP is off",
	extToolServerDown: "ext: server disabled or unreachable",
	extToolDrifted:    "ext: tool definition changed, an admin must pin it again",
}

type mcpCallerAdminKey struct{}

// withMCPCallerAdmin records on the context of one /mcp request whether its
// caller holds admin rights (see callerIsAdmin).
func withMCPCallerAdmin(ctx context.Context, admin bool) context.Context {
	return context.WithValue(ctx, mcpCallerAdminKey{}, admin)
}

// mcpCallerIsAdmin is the mark of the /mcp request, or else the agent
// privilege of channels that are admin-only already (local stdio MCP).
func mcpCallerIsAdmin(ctx context.Context) bool {
	if admin, ok := ctx.Value(mcpCallerAdminKey{}).(bool); ok {
		return admin
	}
	return agentPrivilegeFrom(ctx).admin
}

// extToolAnnotations are the same for every external tool: the bridge cannot
// know what a remote tool does, so it is never presented as read-only.
func extToolAnnotations() map[string]any {
	return map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": true}
}

// mcpExtToolDefs lists the pinned external tools for an admin caller. It
// reads only the provider's cache and never dials.
func mcpExtToolDefs(ctx context.Context) []map[string]any {
	if !mcpCallerIsAdmin(ctx) {
		return nil
	}
	defs := extMCP.ToolDefs()
	out := make([]map[string]any, 0, len(defs))
	for _, def := range defs {
		if !isExtMCPToolName(def.Exported) {
			continue
		}
		out = append(out, map[string]any{
			"name":        def.Exported,
			"description": def.Description,
			"inputSchema": def.InputSchema,
			"annotations": extToolAnnotations(),
		})
	}
	return out
}

// executeExtMCPToolMCP runs one external tool for a /mcp caller. The result
// is wrapped once as untrusted data.
func executeExtMCPToolMCP(ctx context.Context, name string, args map[string]any) map[string]any {
	_, state := extMCP.Lookup(name)
	if state == extToolUnknown {
		return mcpTextResult("Unknown tool: "+name, true)
	}
	if !mcpCallerIsAdmin(ctx) {
		auditExtMCPCall(ctx, name, "denied")
		return mcpPermissionDenied(name)
	}
	if state != extToolReady {
		auditExtMCPCall(ctx, name, "error")
		return mcpTextResult(name+": "+extToolStateReasons[state], true)
	}
	text, failed := callExtMCPTool(ctx, name, args)
	auditExtMCPCall(ctx, name, extAuditOutcome(failed))
	return mcpTextResult(wrapUntrustedData(name, text, maxExtToolOutputBytes), failed)
}

// callExtMCPTool returns the text of one call and whether it failed.
func callExtMCPTool(ctx context.Context, name string, args map[string]any) (string, bool) {
	res, err := extMCP.Call(ctx, name, args)
	if err != nil {
		return "error: " + err.Error(), true
	}
	if res.IsError {
		return "error: " + res.Text, true
	}
	return res.Text, false
}

func extAuditOutcome(failed bool) string {
	if failed {
		return "error"
	}
	return "ok"
}

type extAgentCallerKey struct{}

// withExtAgentCaller marks a call made by an agent run, for the audit actor.
func withExtAgentCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, extAgentCallerKey{}, true)
}

var (
	extAuditServerRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}$`)
	extAuditToolRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

// extAuditTarget is "<server>:<tool>" of an exported name, or "invalid" for
// a name that does not follow ext_<server>__<tool>: a caller's free text
// never reaches the record.
func extAuditTarget(exported string) string {
	rest := strings.TrimPrefix(exported, extToolPrefix)
	server, tool, ok := strings.Cut(rest, "__")
	if !ok || !extAuditServerRE.MatchString(server) || !extAuditToolRE.MatchString(tool) {
		return "invalid"
	}
	return server + ":" + tool
}

// auditExtMCPCall records one external call or refusal: the server and tool
// names and the outcome, never arguments or output.
func auditExtMCPCall(ctx context.Context, exported, result string) {
	if !isExtMCPToolName(exported) {
		return
	}
	actor := "mcp"
	if marked, _ := ctx.Value(extAgentCallerKey{}).(bool); marked {
		actor = "agent"
	}
	origin, _ := ctx.Value(extAuditOriginKey{}).(extAuditOrigin)
	if origin.label == "" {
		origin.label, _ = ctx.Value(requestClientNameKey{}).(string)
	}
	addAuditRecord(AuditRecord{Actor: actor, IP: origin.ip, Label: origin.label, Action: "ext_mcp_call", Result: result, Reason: extAuditTarget(exported)})
}

type extAuditOriginKey struct{}

// extAuditOrigin is who sent the /mcp request behind an external call.
type extAuditOrigin struct{ ip, label string }

// withExtAuditOrigin keeps the address and client label of a /mcp request
// for the ext_mcp_call record of every call it causes.
func withExtAuditOrigin(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, extAuditOriginKey{}, extAuditOrigin{ip: requestRemoteIP(r.RemoteAddr), label: detectClientName(r)})
}

// auditExtAgentCall records an external call or refusal of an agent run.
func auditExtAgentCall(ctx context.Context, exported, result string) {
	auditExtMCPCall(withExtAgentCaller(ctx), exported, result)
}

// agentExtToolSchemas offers the pinned external tools that def names
// exactly, as OpenAI functions.
func (b *Bridge) agentExtToolSchemas(def AgentDefinition) []map[string]any {
	var out []map[string]any
	for _, ext := range extMCP.ToolDefs() {
		if !isExtMCPToolName(ext.Exported) || !b.agentToolAllowed(def, ext.Exported) {
			continue
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ext.Exported,
				"description": ext.Description,
				"parameters":  ext.InputSchema,
			},
		})
	}
	return out
}

// executeAgentExtTool calls an external tool for an agent run that passed
// every gate. The caller wraps the text once; it is never sent through
// executeMCPTool, which would wrap it a second time.
func executeAgentExtTool(ctx context.Context, name string, args map[string]any) string {
	if _, state := extMCP.Lookup(name); state != extToolReady {
		auditExtAgentCall(ctx, name, "error")
		return "error: " + extToolStateReasons[state]
	}
	text, failed := callExtMCPTool(ctx, name, args)
	auditExtAgentCall(ctx, name, extAuditOutcome(failed))
	return text
}

// extToolUnavailableReason explains why an agent run cannot use an external
// tool, in the order of the checks in executeAgentTool after the egress one.
func extToolUnavailableReason(def AgentDefinition, tool string, privilege agentPrivilege) string {
	if extMCP.Mode() == extMCPOff {
		return extToolStateReasons[extToolOff]
	}
	if _, state := extMCP.Lookup(tool); state != extToolReady {
		return extToolStateReasons[state]
	}
	if toolNeedsApproval(def, tool) && !privilege.approved {
		return toolReasonNeedsApproval
	}
	if !privilege.admin {
		return toolReasonNeedsAdmin
	}
	return ""
}
