package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// useAuditStateDir points the private state directory at a fresh temp dir
// and makes sure no persister is left running after the test.
func useAuditStateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	old := bridgePrivateStateDir
	bridgePrivateStateDir = dir
	oldP := auditPersist.Load()
	auditPersist.Store(nil)
	t.Cleanup(func() {
		bridgePrivateStateDir = old
		auditPersist.Store(oldP)
	})
	return dir
}

// newTestAuditPersister installs a persister with a settable clock.
func newTestAuditPersister(t *testing.T) (*auditPersister, *time.Time) {
	t.Helper()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	p := newAuditPersister()
	p.now = func() time.Time { return now }
	auditPersist.Store(p)
	return p, &now
}

func auditFileLines(t *testing.T, dir, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// With persistence off (the default) the audit trail never touches flash.
func TestAuditPersistOffWritesNothing(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	ctx, cancel := context.WithCancel(context.Background())
	bridge.startAuditPersistence(ctx)
	cancel()
	if auditPersist.Load() != nil {
		t.Fatal("a persister started although --audit-persist is off")
	}
	recordAudit(nil, "config_import", "ok", "")
	authTestRequest(bridge, http.MethodPost, "/router/logs/level", `{"level":"info"}`, "test-admin-token", lanTestRemoteAddr)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "audit") {
				t.Fatalf("audit file written with persistence off: %s", e.Name())
			}
		}
	}
}

// Admin records are written in batches, denials never; the file is private
// and holds no body or query secret of the request.
func TestAuditPersistWritesAdminRecordsOnly(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	p, _ := newTestAuditPersister(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})

	authTestRequest(bridge, http.MethodPost, "/router/settings?token=fake-query-secret-4", `{"client_tokens":"codex:fake-client-secret-5","max_context_chars":"x"}`, "test-admin-token", lanTestRemoteAddr)
	recordAudit(nil, "kiosk_write_block", "denied", "/router/settings")
	recordAudit(nil, "config_import", "ok", "")
	if lines := auditFileLines(t, dir, auditFileName); len(lines) != 0 {
		t.Fatalf("records written before the batch: %q", lines)
	}
	p.flush()

	lines := auditFileLines(t, dir, auditFileName)
	if len(lines) != 2 || !strings.Contains(lines[0], `"path":"/router/settings"`) || !strings.Contains(lines[1], "config_import") {
		t.Fatalf("file lines = %q", lines)
	}
	all := strings.Join(lines, "\n")
	for _, bad := range []string{"fake-query-secret-4", "fake-client-secret-5", "test-admin-token", "kiosk_write_block"} {
		if strings.Contains(all, bad) {
			t.Fatalf("audit file holds %q: %s", bad, all)
		}
	}
	info, err := os.Stat(filepath.Join(dir, auditFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("audit file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
}

// At most auditMaxWritesPerHour writes an hour; what is left waits for the
// next hour instead of being written.
func TestAuditPersistRateLimited(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	p, now := newTestAuditPersister(t)
	for i := 0; i < auditMaxWritesPerHour+5; i++ {
		recordAudit(nil, "test_admin", "ok", fmt.Sprint(i))
		p.flush()
	}
	if got := len(auditFileLines(t, dir, auditFileName)); got != auditMaxWritesPerHour {
		t.Fatalf("lines after one hour of flushes = %d, want %d", got, auditMaxWritesPerHour)
	}
	if p.writeCount() != auditMaxWritesPerHour {
		t.Fatalf("writes = %d, want %d", p.writeCount(), auditMaxWritesPerHour)
	}
	*now = now.Add(time.Hour)
	p.flush()
	if got := len(auditFileLines(t, dir, auditFileName)); got != auditMaxWritesPerHour+5 {
		t.Fatalf("lines after the next hour = %d, want %d", got, auditMaxWritesPerHour+5)
	}
}

// More records than the batch holds are dropped from flash (they stay in
// RAM) and counted in one audit_dropped line.
func TestAuditPersistRateLimitedDroppedMarker(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	p, _ := newTestAuditPersister(t)
	for i := 0; i < auditPendingMax+5; i++ {
		recordAudit(nil, "test_admin", "ok", fmt.Sprint(i))
	}
	p.flush()
	lines := auditFileLines(t, dir, auditFileName)
	if len(lines) != auditPendingMax+1 {
		t.Fatalf("lines = %d, want %d plus a marker", len(lines), auditPendingMax)
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, `"action":"audit_dropped"`) || !strings.Contains(last, `"reason":"5"`) {
		t.Fatalf("marker line = %s", last)
	}
}

// The file is rotated at auditMaxFileBytes into one older file, so the
// trail never takes more than twice that on flash.
func TestAuditPersistRotatesAndCaps(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	p, now := newTestAuditPersister(t)
	long := strings.Repeat("r", maxAuditFieldBytes)
	for hour := 0; hour < 20; hour++ {
		for i := 0; i < auditPendingMax; i++ {
			recordAudit(nil, "test_admin", "ok", long)
		}
		p.flush()
		*now = now.Add(time.Hour)
	}
	total := int64(0)
	for _, name := range []string{auditFileName, auditRotatedFileName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if info.Size() > auditMaxFileBytes {
			t.Fatalf("%s has %d bytes, cap %d", name, info.Size(), auditMaxFileBytes)
		}
		total += info.Size()
	}
	if total > 2*auditMaxFileBytes {
		t.Fatalf("audit files take %d bytes", total)
	}
}

// After a restart the saved admin records are back in the ring; broken
// lines and a file larger than the cap are skipped or cut, never fatal.
func TestAuditReloadTailAfterRestart(t *testing.T) {
	dir := useAuditStateDir(t)
	useEmptyAuditTrail(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	older := `{"ts":"2026-06-01T10:00:00Z","actor":"admin","ip":"192.168.1.5","action":"admin_change","result":"ok","method":"POST","path":"/router/wifi","class":"admin"}` + "\n"
	newer := `{"ts":"2026-06-01T11:00:00Z","actor":"admin","ip":"192.168.1.5","action":"admin_change","result":"ok","method":"POST","path":"/router/vpn","class":"admin"}` + "\n" +
		"not json at all\n" + `{"ts":"x","action":""}` + "\n" +
		`{"ts":"2026-06-01T11:05:00Z","actor":"admin","ip":"192.168.1.5","action":"auth_lockout","result":"locked","class":"denial"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, auditRotatedFileName), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, auditFileName), []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}

	newAuditPersister().load()

	recs := auditSnapshotClass(auditClassAdmin)
	if len(recs) != 3 || recs[0].Path != "/router/wifi" || recs[1].Path != "/router/vpn" || recs[2].Action != "auth_lockout" {
		t.Fatalf("reloaded records = %+v", recs)
	}
	if recs[2].Class != auditClassAdmin {
		t.Fatalf("reloaded record keeps a class from the file: %+v", recs[2])
	}

	useEmptyAuditTrail(t)
	big := strings.Repeat(strings.TrimSpace(older)+"\n", 3*auditMaxFileBytes/len(older))
	if err := os.WriteFile(filepath.Join(dir, auditFileName), []byte("garbage-first-line"+big), 0o600); err != nil {
		t.Fatal(err)
	}
	newAuditPersister().load()
	if got := len(auditSnapshotClass(auditClassAdmin)); got == 0 || got > maxAuditItems {
		t.Fatalf("records from an oversized file = %d, want 1..%d", got, maxAuditItems)
	}
}

// When the state directory cannot be used the trail stays in RAM: the
// persister turns itself off after the first failed write.
func TestAuditPersistDisabledWhenStateDirUnusable(t *testing.T) {
	useAuditStateDir(t)
	useEmptyAuditTrail(t)
	logLines := captureAuditLog(t)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	bridgePrivateStateDir = blocker
	p, _ := newTestAuditPersister(t)
	recordAudit(nil, "config_import", "ok", "")
	p.flush()
	if !p.isDisabled() {
		t.Fatal("persister still on after the state directory failed")
	}
	recordAudit(nil, "config_import", "ok", "again")
	if p.pendingCount() != 0 {
		t.Fatal("a disabled persister still queues records")
	}
	if got := len(auditSnapshotClass(auditClassAdmin)); got != 2 {
		t.Fatalf("RAM trail = %d records, want 2", got)
	}
	found := false
	for _, line := range logLines() {
		found = found || strings.Contains(line, "audit persistence off")
	}
	if !found {
		t.Fatalf("no log line about the fallback: %q", logLines())
	}
}

// The init script defines TIINY_AUDIT_PERSIST (off) and forwards it, so the
// owner can turn persistence on there.
func TestInitScriptForwardsAuditPersist(t *testing.T) {
	raw, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	if !regexp.MustCompile(`(?m)^TIINY_AUDIT_PERSIST=""`).MatchString(script) {
		t.Error(`init script has no TIINY_AUDIT_PERSIST="" default line`)
	}
	if !strings.Contains(script, `env "TIINY_AUDIT_PERSIST=$TIINY_AUDIT_PERSIST"`) {
		t.Error("init script does not forward TIINY_AUDIT_PERSIST")
	}
	for value, want := range map[string]bool{"1": true, "true": true, "": false, "0": false, "no": false} {
		t.Setenv("TIINY_AUDIT_PERSIST", value)
		if got := auditPersistFromEnv(); got != want {
			t.Errorf("TIINY_AUDIT_PERSIST=%q gives %v, want %v", value, got, want)
		}
	}
}
