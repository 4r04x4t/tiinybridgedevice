package main

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

var kioskReadOnlyPaths = []string{
	"/health",
	"/stats",
	"/metrics",
	"/device.json",
	"/router/about",
	"/router/info",
	"/router/devices",
	"/router/telegram",
	"/router/settings",
	"/router/route",
	"/router/logs",
	"/router/logs/report",
	"/router/models/library",
	"/router/hf/ollama/status",
	"/router/hf/ollama/models",
	"/api/v1/models",
	"/api/v1/npu/status",
	"/api/v1/sys/status",
	"/api/v1/sys/storage",
	"/api/v1/sys/performance",
	"/api/v1/sys/ac_power/",
	"/manage/vault/kb/sources/files",
	"/manage/vault/kb/query",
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
	path := r.URL.Path
	if path == "/" || path == "/ui" || path == "/v1/models" {
		return true
	}
	for _, allowed := range kioskReadOnlyPaths {
		if path == allowed || strings.HasPrefix(path, allowed+"/") {
			return true
		}
	}
	return false
}

func writeKioskForbidden(w http.ResponseWriter) {
	writeOpenAIError(w, http.StatusForbidden, "permission_error", "kiosk_read_only", "kiosk token permits read-only requests only")
}
