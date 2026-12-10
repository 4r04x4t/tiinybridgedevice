package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func auditRecordsWith(action string) []AuditRecord {
	var out []AuditRecord
	for _, rec := range auditSnapshot() {
		if rec.Action == action {
			out = append(out, rec)
		}
	}
	return out
}

func assertAuditHoldsNo(t *testing.T, secrets ...string) {
	t.Helper()
	raw, _ := json.Marshal(auditSnapshot())
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("audit trail holds %q: %s", secret, raw)
		}
	}
}

// A lockout after repeated wrong tokens is an admin record (it outlives a
// flood of denials). Lockouts in a row merge into one record with a count,
// so many addresses cannot push other admin records out.
func TestAuthLockoutAudited(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	for host := 1; host <= 3; host++ {
		ip := fmt.Sprintf("192.168.1.%d", 70+host)
		// Earlier wrong guesses, so the next one locks the address out.
		for i := 1; i < authLockoutLimit; i++ {
			bridge.authFailures.Record(ip)
		}
		bridge.authFailures.now = func() time.Time { return time.Now().Add(260 * time.Second) } // past the longest backoff, inside the window
		authTestRequest(bridge, http.MethodGet, "/v1/models", "", "wrong-token-x", ip+":4000")
		bridge.authFailures.now = time.Now
	}
	recs := auditRecordsWith("auth_lockout")
	if len(recs) != 1 {
		t.Fatalf("lockout records = %+v, want one merged record", recs)
	}
	if got := recs[0]; got.Class != auditClassAdmin || got.Result != "locked" || got.Count != 3 || got.IP != "192.168.1.73" {
		t.Fatalf("lockout record = %+v", got)
	}
	assertAuditHoldsNo(t, "wrong-token-x")
}

// Telegram admin commands and admin buttons are recorded with the sender's
// user id and the command word only: arguments can carry Wi-Fi passwords
// or tokens. A refused admin command is a denial.
func TestTelegramAdminCommandAndCallbackAuditedWithoutArgs(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge, capture, _ := newTelegramAdminBridge(t, "7")

	sendTelegramText(bridge, capture, 7, 7, "/unload_all")
	sendTelegramText(bridge, capture, 8, 8, "/set telegram_token fake-tg-secret-3")
	sendTelegramText(bridge, capture, 7, 7, "/help")
	bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
		ID: "cb", From: &tgUser{ID: 8}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: 8}}, Data: "menu:logs",
	})
	var tok string
	tgConfirmMu.Lock()
	for key := range tgConfirmStore {
		tok = key
	}
	tgConfirmMu.Unlock()
	bridge.handleTGCallbackQuery(context.Background(), capture.client(), &tgCallbackQuery{
		ID: "cb2", From: &tgUser{ID: 7}, Message: &tgMessage{MessageID: 3, Chat: tgChat{ID: 7}}, Data: "cfm:" + tok,
	})

	want := []struct{ action, result, reason, actor, class string }{
		{"tg_admin", "run", "/unload_all", "telegram:7", auditClassAdmin},
		{"tg_admin", "denied", "/set", "telegram:8", auditClassDenial},
		{"tg_admin_button", "denied", "menu:logs", "telegram:8", auditClassDenial},
		{"tg_admin_confirm", "run", "/unload_all", "telegram:7", auditClassAdmin},
	}
	var got []AuditRecord
	for _, rec := range auditSnapshot() {
		if strings.HasPrefix(rec.Action, "tg_admin") {
			got = append(got, rec)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("telegram records = %+v", got)
	}
	for i, w := range want {
		g := got[i]
		if g.Action != w.action || g.Result != w.result || g.Reason != w.reason || g.Actor != w.actor || g.Class != w.class {
			t.Errorf("record %d = %+v, want %+v", i, g, w)
		}
	}
	assertAuditHoldsNo(t, "fake-tg-secret-3", "telegram_token")
}

// MCP tools that change state are recorded with the tool name and its
// action word; read-only tools are not.
func TestMCPStateToolAudited(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{})
	ctx := context.Background()

	bridge.executeMCPTool(ctx, "tiiny_stats", nil)
	bridge.executeMCPTool(ctx, "tiiny_webapp_control", map[string]any{"action": "list"})
	if recs := auditRecordsWith("mcp_tool"); len(recs) != 0 {
		t.Fatalf("read-only tools recorded: %+v", recs)
	}

	bridge.executeMCPTool(ctx, "route_set", map[string]any{"client": "codex", "mode": "auto"})
	bridge.executeMCPTool(ctx, "tiiny_model_control", map[string]any{"action": "start", "model_id": "../fake-model-arg"})
	recs := auditRecordsWith("mcp_tool")
	if len(recs) != 2 {
		t.Fatalf("mcp records = %+v", recs)
	}
	if recs[0].Reason != "route_set" || recs[0].Result != "ok" || recs[0].Actor != "mcp" {
		t.Fatalf("route_set record = %+v", recs[0])
	}
	if recs[1].Reason != "tiiny_model_control:start" || recs[1].Result != "error" {
		t.Fatalf("model control record = %+v", recs[1])
	}
	assertAuditHoldsNo(t, "fake-model-arg")
}
