package main

import (
	"net/http"
	"strings"
	"testing"
)

// kioskSpecNoRoutes are GET targets whose SPEC.md route-table row (section
// 3.2) says Kiosk = no, or that sit under a kiosk route but are not listed in
// its Kiosk column. The kiosk list used to match every sub-path of an entry,
// so "/api/v1/models" opened the native importer (proxied with the bridge's
// own device credential) and "/router/telegram" opened the admins' pending
// approvals.
var kioskSpecNoRoutes = []string{
	// /v1/* other than GET /v1/models, and the other client APIs.
	"/v1/models/model-a", "/v1/batch/job-1", "/v1/files",
	"/anthropic/v1/models", "/ollama/api/tags",
	"/.well-known/agent.json", "/a2a/tasks",
	// /api/v1/* other than the listed status paths.
	"/api/v1/models/import", "/api/v1/models/import/config", "/api/v1/models/import/jobs",
	"/api/v1/models/import/residuals", "/api/v1/models/import/events", "/api/v1/models/import/toolkits",
	"/api/v1/models/import/inspect", "/api/v1/models/import/status",
	"/api/v1/models/model-a", "/api/v1/models/model-a/start", "/api/v1/models/online_models",
	"/api/v1/npu/status/extra", "/api/v1/sys/status/extra", "/api/v1/tasks", "/api/v1/webapp/running",
	// /manage/* other than the two Vault reads.
	"/manage/auth/user", "/manage/wifi/sys/wifi/connection_status", "/manage/vault/files",
	"/manage/vault/kb/sources/files/x", "/manage/vault/kb/sources/abc", "/manage/vault/kb/query/x",
	"/manage/connector/list", "/manage/agents/list", "/manage/p8800/status",
	"/webapp/8080/",
	// /router/* rows and sub-paths outside the Kiosk column.
	"/router/selftest", "/router/time", "/router/token", "/router/transport",
	"/router/autostart", "/router/devices/select", "/router/settings/x", "/router/info/x",
	"/router/wifi", "/router/vpn", "/router/dyndns", "/router/config/export",
	"/router/route/aliases", "/router/tokens/ephemeral", "/router/client-config",
	"/router/logs/level", "/router/logs/stream", "/router/logs/report", "/router/audit",
	"/router/telegram/command", "/router/telegram/approvals", "/router/telegram/approvals/abc",
	"/router/hf/search", "/router/hf/files", "/router/hf/resolve", "/router/hf/compatible",
	"/router/hf/import", "/router/hf/import/config",
	"/router/hf/ollama/pull", "/router/hf/ollama/chat", "/router/hf/ollama/status/x",
	"/router/models/library/x", "/router/modeltest", "/router/presets", "/router/webhooks",
	"/router/pipelines", "/router/research", "/router/agents", "/router/agents/runs",
	"/router/local-session/abc",
}

// kioskSpecYesRoutes are the paths SPEC.md marks for kiosk reads.
var kioskSpecYesRoutes = []string{
	"/health", "/stats", "/metrics", "/device.json", "/v1/models",
	"/api/v1/models", "/api/v1/models/running", "/api/v1/npu/status",
	"/api/v1/sys/status", "/api/v1/sys/storage", "/api/v1/sys/storage/llm", "/api/v1/sys/storage/agent",
	"/api/v1/sys/performance", "/api/v1/sys/ac_power/",
	"/manage/vault/kb/sources/files", "/manage/vault/kb/query",
	"/router/info", "/router/settings", "/router/devices", "/router/route", "/router/logs",
	"/router/telegram", "/router/hf/ollama/status", "/router/hf/ollama/models", "/router/models/library",
}

func TestKioskTokenFollowsSPECKioskColumn(t *testing.T) {
	m := newSecurityMatrix(t)
	m.device.Take()
	for _, path := range kioskSpecNoRoutes {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := m.do(method, path, matrixKioskToken, m.lanRemote())
			if method == http.MethodHead {
				if rec.Code != http.StatusForbidden {
					t.Errorf("HEAD %s = %d, want 403", path, rec.Code)
				}
				continue
			}
			assertRefused(t, "GET "+path, rec, http.StatusForbidden, "kiosk_read_only")
		}
	}
	if reached := m.device.Take(); len(reached) != 0 {
		t.Errorf("refused kiosk requests reached the device: %q", reached)
	}
	for _, path := range kioskSpecYesRoutes {
		rec := m.do(http.MethodGet, path, matrixKioskToken, m.lanRemote())
		if rec.Code == http.StatusUnauthorized || strings.Contains(rec.Body.String(), "kiosk_read_only") {
			t.Errorf("kiosk GET %s = %d %s, want it allowed", path, rec.Code, rec.Body.String())
		}
	}
}
