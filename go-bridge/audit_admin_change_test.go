package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// captureAuditLog collects the syslog copies of admin records.
func captureAuditLog(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	old := auditLogf
	auditLogf = func(format string, args ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	t.Cleanup(func() { auditLogf = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func adminAuditRecords() []AuditRecord {
	return auditSnapshotClass(auditClassAdmin)
}

// A settings change is recorded with method, path, status and the caller's
// credential. Neither the body nor the query string reaches the record, so a
// token sent with the change never lands in the trail.
func TestAuditAdminChangeRecordedWithoutSecret(t *testing.T) {
	useEmptyAuditTrail(t)
	logLines := captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	body := `{"client_tokens":"codex:fake-client-secret-1","max_context_chars":"not-a-number"}`

	rec := authTestRequest(bridge, http.MethodPost, "/router/settings?token=fake-query-secret-2", body, "test-admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("settings with a bad field = %d %s", rec.Code, rec.Body.String())
	}

	recs := adminAuditRecords()
	if len(recs) != 1 {
		t.Fatalf("admin records = %+v, want one", recs)
	}
	got := recs[0]
	if got.Action != "admin_change" || got.Method != http.MethodPost || got.Path != "/router/settings" ||
		got.Result != "error 400" || got.Actor != "admin" || got.IP != "192.168.1.50" {
		t.Fatalf("record = %+v", got)
	}
	raw, _ := json.Marshal(recs)
	all := string(raw) + strings.Join(logLines(), "\n")
	for _, secret := range []string{"fake-client-secret-1", "fake-query-secret-2", "test-admin-token"} {
		if strings.Contains(all, secret) {
			t.Fatalf("audit trail holds %q: %s", secret, all)
		}
	}
	if lines := logLines(); len(lines) != 1 || !strings.Contains(lines[0], "[audit]") || !strings.Contains(lines[0], "/router/settings") {
		t.Fatalf("syslog copy = %q", lines)
	}
}

// The actor is the credential the bridge checked, never the self-declared
// client name or User-Agent; that label is kept apart.
func TestAuditActorIsCredentialNotUserAgent(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	req := lanTestRequest(http.MethodPost, "/router/logs/level", strings.NewReader(`{"level":"info"}`))
	req.Header.Set("Authorization", "Bearer test-admin-token")
	req.Header.Set("User-Agent", "telegram-bot")
	req.Header.Set("X-Tiiny-Client", "telegram")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("log level = %d %s", rec.Code, rec.Body.String())
	}
	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Actor != "admin" || recs[0].Label != "telegram" {
		t.Fatalf("records = %+v, want actor admin with label telegram", recs)
	}

	open := newRouteTestBridge(t, Config{})
	rec = authTestRequest(open, http.MethodPost, "/router/logs/level", `{"level":"info"}`, "", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("open mode log level = %d", rec.Code)
	}
	recs = adminAuditRecords()
	if last := recs[len(recs)-1]; last.Actor != "open" {
		t.Fatalf("open mode actor = %+v", last)
	}
}

// A handler that records its own detail (log_level_set) gives the one record
// of the request its action and reason; the request is not recorded twice.
func TestAuditHandlerDetailJoinsTheAdminChangeRecord(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	rec := authTestRequest(bridge, http.MethodPost, "/router/logs/level", `{"level":"warn"}`, "test-admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("log level = %d", rec.Code)
	}
	t.Cleanup(func() { setGlobalLogLevel("info") })
	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Action != "log_level_set" || recs[0].Reason != "warn" ||
		recs[0].Path != "/router/logs/level" || recs[0].Result != "ok" {
		t.Fatalf("records = %+v", recs)
	}
}

// Removing a webhook was not recorded at all; it is now.
func TestAuditWebhookDeleteRecorded(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	authTestRequest(bridge, http.MethodDelete, "/router/webhooks?id=wh-none", "", "test-admin-token", lanTestRemoteAddr)
	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Method != http.MethodDelete || recs[0].Path != "/router/webhooks" {
		t.Fatalf("records = %+v", recs)
	}
}

// Reads and POSTs that change nothing (a chat test, a search) stay out of
// the trail, so it holds only real changes.
func TestAuditNonChangingAdminRequestsNotRecorded(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/router/settings", ""},
		{http.MethodGet, "/router/audit", ""},
		{http.MethodPost, "/router/hf/ollama/chat", `{}`},
		{http.MethodPost, "/router/hf/search", `{}`},
	} {
		authTestRequest(bridge, c.method, c.path, c.body, "test-admin-token", lanTestRemoteAddr)
	}
	if recs := adminAuditRecords(); len(recs) != 0 {
		t.Fatalf("non-changing requests recorded: %+v", recs)
	}
}

func TestAuditedChangeRoutesTable(t *testing.T) {
	changes := []string{
		"/router/settings", "/router/wifi", "/router/vpn", "/router/token", "/router/tokens/ephemeral",
		"/router/factory-reset", "/router/upload-sysupgrade", "/router/upload-tplink", "/router/telegram",
		"/router/telegram/command", "/router/telegram/approvals/abc", "/router/agents/x/run",
		"/router/hf/ollama/delete", "/manage/auth/sys/reboot", "/api/v1/sys/update",
	}
	for _, path := range changes {
		if !isAuditedChange(http.MethodPost, path) {
			t.Errorf("POST %s is not audited", path)
		}
		if isAuditedChange(http.MethodGet, path) {
			t.Errorf("GET %s is audited", path)
		}
	}
	for _, path := range []string{"/router/hf/ollama/chat", "/router/modeltest", "/router/research", "/router/selftest", "/v1/chat/completions", "/router/about"} {
		if isAuditedChange(http.MethodPost, path) {
			t.Errorf("POST %s is audited but changes nothing", path)
		}
	}
}
