package main

import (
	"crypto/subtle"
	"net/http"
)

// kioskReadOnlyPaths are the exact paths a kiosk token may read (GET and
// HEAD), as marked in the Kiosk column of SPEC.md section 3.2. Sub-paths are
// not included: a prefix match opened the native importer under
// /api/v1/models/import* and the pending approvals under /router/telegram/.
var kioskReadOnlyPaths = map[string]bool{
	"/":                              true,
	"/ui":                            true,
	"/health":                        true,
	"/stats":                         true,
	"/stats/history":                 true,
	"/metrics":                       true,
	"/device.json":                   true,
	"/v1/models":                     true,
	"/router/about":                  true,
	"/router/info":                   true,
	"/router/devices":                true,
	"/router/telegram":               true,
	"/router/settings":               true,
	"/router/route":                  true,
	"/router/logs":                   true,
	"/router/models/library":         true,
	"/router/hf/ollama/status":       true,
	"/router/hf/ollama/models":       true,
	"/router/hf/ollama/ps":           true,
	"/api/v1/models":                 true,
	"/api/v1/models/running":         true,
	"/api/v1/npu/status":             true,
	"/api/v1/sys/status":             true,
	"/api/v1/sys/storage":            true,
	"/api/v1/sys/storage/llm":        true,
	"/api/v1/sys/storage/agent":      true,
	"/api/v1/sys/performance":        true,
	"/api/v1/sys/ac_power/":          true,
	"/manage/vault/kb/sources/files": true,
	"/manage/vault/kb/query":         true,
}

func (b *Bridge) isKioskCredential(r *http.Request) bool {
	if b.cfg.KioskToken == "" {
		return false
	}
	token := []byte(extractClientBearerOrKey(r))
	return len(token) == len(b.cfg.KioskToken) &&
		subtle.ConstantTimeCompare(token, []byte(b.cfg.KioskToken)) == 1
}

func (b *Bridge) kioskRequestAllowed(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return kioskReadOnlyPaths[r.URL.Path]
}

func writeKioskForbidden(w http.ResponseWriter) {
	writeOpenAIError(w, http.StatusForbidden, "permission_error", "kiosk_read_only", "kiosk token permits read-only requests only")
}
