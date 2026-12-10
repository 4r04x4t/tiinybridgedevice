package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func servedWebUI(t *testing.T) string {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("WebUI status = %d", rec.Code)
	}
	return rec.Body.String()
}

func TestWebUIEscapesServerDataBeforeParsingItAsHTML(t *testing.T) {
	page := servedWebUI(t)
	// Values that come from the device, the LAN discovery reply, uploaded
	// file names or other clients must never be interpolated raw.
	raw := []string{
		"${m.display_name || m.name || m.id}</div>", "<code>${m.id}</code>", "<b>${m.status || ''}</b>",
		"${name}</span>", "<b>${apps[k]}</b>", "<code>${k}</code>",
		"${d.device_name || 'Tiiny'}", "<code>${d.ip}</code>", "${d.device_id || ''}", "${d.data_state || ''}",
		"${npuState}", "${n.data?.npu?.status_message || ''}", "${clientSummary}",
	}
	for _, expression := range raw {
		if strings.Contains(page, expression) {
			t.Errorf("WebUI still interpolates %s into HTML without esc()", expression)
		}
	}
	for _, escaped := range []string{"${esc(m.id)}", "${esc(name)}", "${esc(d.device_name || 'Tiiny')}", "${esc(clientSummary)}"} {
		if !strings.Contains(page, escaped) {
			t.Errorf("WebUI lacks the escaped form %s", escaped)
		}
	}
}

func TestWebUIRequestsCarryTheToken(t *testing.T) {
	page := servedWebUI(t)
	if strings.Contains(page, "new EventSource(") {
		t.Errorf("WebUI uses EventSource, which cannot send the Authorization header")
	}
	for _, marker := range []string{
		`fetch('/router/logs/stream' + qs, { headers: hdrs(`,
		`<a href="/router/logs/report" data-auth-download=`,
		`<a href="/manage/vault/v1/backup" data-auth-download=`,
		`a[data-auth-download]`,
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	if strings.Contains(page, "(aRes && aRes.agents)") || !strings.Contains(page, "aRes.data.agents") {
		t.Errorf("Agents tab does not read the list from the api() result data")
	}
}
