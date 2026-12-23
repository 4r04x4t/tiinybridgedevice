package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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

const (
	maxEphemeralTokens = 256
	maxEphemeralTTL    = 24 * time.Hour

	defaultEphemeralTTL = time.Hour
)

var (
	ephemeralMu     sync.Mutex
	ephemeralTokens = make(map[string]ephemeralTokenEntry)
)

func issueEphemeralToken(name string, ttl time.Duration, cloud bool) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = defaultEphemeralTTL
	}
	ttl = min(ttl, maxEphemeralTTL)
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
	for _, p := range []string{secretsEnvPath, "secrets.env"} {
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
				if val := unquoteEnvValue(kv[1]); val != "" {
					return val
				}
			}
		}
	}
	return ""
}

// parseEphemeralTTL reads the ttl of a token request: empty means the default,
// and a longer lifetime than allowed is cut to the maximum. A value it cannot
// read is an error, because the default may be longer than what was asked for.
func parseEphemeralTTL(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return defaultEphemeralTTL, nil
	}
	ttl, err := time.ParseDuration(value)
	if err != nil || ttl <= 0 {
		return 0, errors.New(`ttl must be a positive duration such as "30m" or "24h" (24h at most)`)
	}
	return min(ttl, maxEphemeralTTL), nil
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
	// An empty body asks for a token with the defaults.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "invalid JSON body: "+err.Error())
		return
	}
	ttl, err := parseEphemeralTTL(req.TTL)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_ttl", err.Error())
		return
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
