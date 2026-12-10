package main

import (
	"context"
	"strconv"
)

// Audit record points outside the HTTP admin routes: Telegram admin
// commands and buttons (they arrive on the public webhook or by polling, so
// the ServeHTTP hook never sees them) and MCP tools that change state. Only
// the command word, the button id or the tool and action name are kept:
// arguments can carry Wi-Fi passwords, tokens or file paths.

func tgAuditActor(ctx context.Context) string {
	return "telegram:" + strconv.FormatInt(tgSenderID(ctx), 10)
}

func tgAuditResult(allowed bool) string {
	if allowed {
		return "run"
	}
	return "denied"
}

// auditTGCommand records an admin command, run or refused. User commands
// and plain text are not recorded.
func (b *Bridge) auditTGCommand(ctx context.Context, chatID int64, text string) {
	if !tgIsAdminCommand(text) {
		return
	}
	recordAuditAs(tgAuditActor(ctx), "", "tg_admin", tgAuditResult(b.tgAdminAllowed(ctx, chatID)), tgCommandWord(text))
}

// auditTGButton records a tap on an admin-only button, run or refused.
func (b *Bridge) auditTGButton(ctx context.Context, chatID int64, data string) {
	if !tgAdminCallbacks[data] {
		return
	}
	recordAuditAs(tgAuditActor(ctx), "", "tg_admin_button", tgAuditResult(b.tgAdminAllowed(ctx, chatID)), data)
}

// auditTGConfirmed records a confirmed command right before it runs.
func auditTGConfirmed(ctx context.Context, cmd string) {
	recordAuditAs(tgAuditActor(ctx), "", "tg_admin_confirm", "run", tgCommandWord(cmd))
}

// mcpAuditedTools are the MCP tools that change bridge or device state.
// tiiny_webapp_control counts only for its changing actions.
var mcpAuditedTools = map[string]bool{
	"route_set": true, "tiiny_model_control": true, "tiiny_webapp_control": true, "agent_run": true,
	"tiiny_hf_pull": true, "tiiny_hf_delete": true, "tiiny_hf_load": true, "tiiny_hf_unload": true,
}

func auditMCPTool(name string, args, result map[string]any) {
	if !mcpAuditedTools[name] || !mcpToolSideEffect(name, args) {
		return
	}
	reason := name
	if action, _ := args["action"].(string); isAuditWord(action) {
		reason += ":" + action
	}
	outcome := "ok"
	if isErr, _ := result["isError"].(bool); isErr {
		outcome = "error"
	}
	recordAuditAs("mcp", "", "mcp_tool", outcome, reason)
}

// isAuditWord accepts a short lower-case action name; anything else (a
// path, free text) stays out of the record.
func isAuditWord(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}
