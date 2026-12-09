package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type ephemeralTokenEntry struct {
	Name      string
	ExpiresAt time.Time
	Cloud     bool
}

const maxEphemeralTokens = 256

var (
	ephemeralMu     sync.Mutex
	ephemeralTokens = make(map[string]ephemeralTokenEntry)
)

func issueEphemeralToken(name string, ttl time.Duration, cloud bool) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	if strings.TrimSpace(name) == "" {
		name = "ephemeral"
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	tok := "tiiny_eph_" + hex.EncodeToString(raw)
	exp := time.Now().Add(ttl)

	ephemeralMu.Lock()
	now := time.Now()
	for k, v := range ephemeralTokens {
		if now.After(v.ExpiresAt) {
			delete(ephemeralTokens, k)
		}
	}
	if len(ephemeralTokens) >= maxEphemeralTokens {
		var oldestKey string
		var oldestExpiry time.Time
		for key, entry := range ephemeralTokens {
			if oldestExpiry.IsZero() || entry.ExpiresAt.Before(oldestExpiry) {
				oldestKey = key
				oldestExpiry = entry.ExpiresAt
			}
		}
		delete(ephemeralTokens, oldestKey)
	}
	ephemeralTokens[tok] = ephemeralTokenEntry{Name: name, ExpiresAt: exp, Cloud: cloud}
	ephemeralMu.Unlock()
	return tok, exp, nil
}

func matchEphemeralToken(tok string) (ephemeralTokenEntry, bool) {
	if tok == "" {
		return ephemeralTokenEntry{}, false
	}
	ephemeralMu.Lock()
	defer ephemeralMu.Unlock()
	now := time.Now()
	for k, v := range ephemeralTokens {
		if now.After(v.ExpiresAt) {
			delete(ephemeralTokens, k)
			continue
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(k)) == 1 {
			return v, true
		}
	}
	return ephemeralTokenEntry{}, false
}

func (b *Bridge) clientAllowsCloud(r *http.Request) bool {
	if b.cfg.BridgeToken == "" && b.cfg.ClientTokens == "" {
		return true
	}
	tok := extractClientBearerOrKey(r)
	if tok == "" {
		return false
	}
	if b.isAdminRequest(r) {
		return true
	}
	if e, ok := matchEphemeralToken(tok); ok {
		return e.Cloud
	}
	for _, entry := range strings.Split(b.cfg.ClientTokens, ",") {
		segs := strings.Split(strings.TrimSpace(entry), ":")
		kv := strings.SplitN(segs[0], "=", 2)
		if len(kv) != 2 {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(strings.TrimSpace(kv[1]))) != 1 {
			continue
		}
		for _, opt := range segs[1:] {
			if strings.EqualFold(strings.TrimSpace(opt), "cloud=true") || strings.EqualFold(strings.TrimSpace(opt), "cloud=1") {
				return true
			}
		}
		return false
	}
	return false
}

func loadUpstreamCloudKey(envName string) string {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		return v
	}
	for _, p := range []string{"/etc/tiiny-bridge/secrets.env", "secrets.env"} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			kv := strings.SplitN(line, "=", 2)
			if len(kv) == 2 && strings.TrimSpace(kv[0]) == envName {
				val := strings.Trim(strings.TrimSpace(kv[1]), `"'`)
				if val != "" {
					return val
				}
			}
		}
	}
	return ""
}

func (b *Bridge) handleRouterEphemeralToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var req struct {
		Name   string `json:"name"`
		TTL    string `json:"ttl"`
		Cloud  bool   `json:"cloud"`
		Format string `json:"format"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ttl := time.Hour
	if strings.TrimSpace(req.TTL) != "" {
		if parsed, err := time.ParseDuration(strings.TrimSpace(req.TTL)); err == nil && parsed > 0 {
			ttl = parsed
		}
	}
	tok, exp, err := issueEphemeralToken(req.Name, ttl, req.Cloud)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if r.URL.Query().Get("format") == "raw" || req.Format == "raw" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(tok + "\n"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":       tok,
		"name":        req.Name,
		"cloud":       req.Cloud,
		"expires_at":  exp.UTC().Format(time.RFC3339),
		"ttl_seconds": int(ttl.Seconds()),
	})
}
