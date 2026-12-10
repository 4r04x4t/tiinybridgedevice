package main

import (
	"context"
	"strings"
	"testing"
)

// A record queued just before a restart (POST /router/settings with
// restart:true answers, then the init script sends SIGTERM) must be on flash
// when the shutdown flush returns, without waiting for the 2-minute ticker.
func TestAuditShutdownFlushWritesQueuedRecord(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token", AuditPersist: true})
	ctx, cancel := context.WithCancel(context.Background())
	bridge.startAuditPersistence(ctx)
	recordAudit(nil, "config_import", "ok", "")
	cancel()
	flushAuditOnShutdown()

	lines := auditFileLines(t, dir, auditFileName)
	if len(lines) != 1 || !strings.Contains(lines[0], `"action":"config_import"`) {
		t.Fatalf("file lines after the shutdown flush = %q", lines)
	}
}

// The shutdown flush is one write per restart, so it is not refused when the
// hourly budget is already used up.
func TestAuditShutdownFlushIgnoresHourlyBudget(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	p, _ := newTestAuditPersister(t)
	for i := 0; i < auditMaxWritesPerHour; i++ {
		recordAudit(nil, "test_admin", "ok", "")
		p.flush()
	}
	recordAudit(nil, "config_import", "ok", "last")
	p.flush()
	if got := len(auditFileLines(t, dir, auditFileName)); got != auditMaxWritesPerHour {
		t.Fatalf("lines before shutdown = %d, want %d", got, auditMaxWritesPerHour)
	}
	flushAuditOnShutdown()
	lines := auditFileLines(t, dir, auditFileName)
	if len(lines) != auditMaxWritesPerHour+1 || !strings.Contains(lines[len(lines)-1], `"reason":"last"`) {
		t.Fatalf("last line after the shutdown flush = %q (%d lines)", lines[len(lines)-1], len(lines))
	}
	if p.pendingCount() != 0 {
		t.Fatalf("pending after the shutdown flush = %d, want 0", p.pendingCount())
	}
}

// With persistence off the shutdown flush does nothing.
func TestAuditShutdownFlushWithoutPersister(t *testing.T) {
	useAuditStateDir(t)
	flushAuditOnShutdown()
}
