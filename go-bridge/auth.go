package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type AuthStore struct {
	mu    sync.RWMutex
	token string
}

func newAuthStore(initial string) *AuthStore {
	return &AuthStore{token: strings.TrimSpace(initial)}
}

func (a *AuthStore) Get() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.token
}

func (a *AuthStore) Set(tok string) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return
	}
	a.mu.Lock()
	a.token = tok
	a.mu.Unlock()
}

// extractTokenFromJSON recursively searches common Tiiny auth response keys for a token/api_key.
func extractTokenFromJSON(raw []byte) string {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ""
	}
	return findTokenValue(parsed)
}

func findTokenValue(v any) string {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"api_key", "auth_key", "auth_token", "access_token", "token", "key"} {
			if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		for _, val := range x {
			if found := findTokenValue(val); found != "" {
				return found
			}
		}
	case []any:
		for _, item := range x {
			if found := findTokenValue(item); found != "" {
				return found
			}
		}
	}
	return ""
}

func (b *Bridge) loginWithPassword(ctx context.Context, password string) (int, []byte, error) {
	base := b.activeDeviceURL()
	if base == nil {
		base = b.openaiURL
	}
	payload, _ := json.Marshal(map[string]string{"password": password})
	code, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/account/auth", "auth.api.tiiny.local", payload)
	if err != nil {
		return 0, nil, err
	}
	if code < 400 {
		if tok := extractTokenFromJSON(raw); tok != "" {
			b.auth.Set(tok)
		}
	}
	return code, raw, nil
}

func extractClientCredential(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}

// ensureAuthFromRequest exchanges a client-supplied Tiiny password (via Bearer or x-api-key)
// for a real Tiiny auth_key when no token is loaded yet.
var (
	authRefreshMu   sync.Mutex
	lastAuthRefresh time.Time
)

func (b *Bridge) ensureAuthFromRequest(ctx context.Context, r *http.Request) {
	if b.auth.Get() != "" || strings.TrimSpace(b.cfg.TiinyPassword) == "" {
		return
	}
	b.refreshTiinyAuthOn401(ctx)
}

func (b *Bridge) refreshTiinyAuthOn401(ctx context.Context) bool {
	if strings.TrimSpace(b.cfg.TiinyPassword) == "" {
		return false
	}
	authRefreshMu.Lock()
	if time.Since(lastAuthRefresh) < 30*time.Second {
		authRefreshMu.Unlock()
		return false
	}
	lastAuthRefresh = time.Now()
	authRefreshMu.Unlock()

	code, _, err := b.loginWithPassword(ctx, b.cfg.TiinyPassword)
	if err == nil && code < 400 && b.auth.Get() != "" {
		recordAudit(nil, "tiiny_auth_refresh", "ok", "")
		return true
	}
	recordAudit(nil, "tiiny_auth_refresh", "error", fmt.Sprintf("http=%d err=%v", code, err))
	return false
}

func (b *Bridge) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
		Persist  bool   `json:"persist"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Password == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Missing password"}`)))
		return
	}

	code, raw, err := b.loginWithPassword(r.Context(), req.Password)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
		return
	}
	if code >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(normalizeErrorBytes(code, raw))
		return
	}

	var authResp any
	_ = json.Unmarshal(raw, &authResp)

	// Also fetch /api/v1/connect account info using the captured token.
	var connectResp any
	if base := b.activeDeviceURL(); base != nil {
		cCode, cRaw, cErr := b.callDevice(r.Context(), base, http.MethodPost, "/api/v1/connect", "auth.api.tiiny.local", []byte("{}"))
		if cErr == nil && cCode < 400 {
			_ = json.Unmarshal(cRaw, &connectResp)
		}
	}

	persisted := false
	persistNote := ""
	if req.Persist {
		updates := map[string]string{"TIINY_PASSWORD": req.Password}
		if tok := b.auth.Get(); tok != "" {
			updates["TIINY_API_KEY"] = tok
		}
		ok, pErr := persistInitEnvVars(updates)
		persisted = ok
		if pErr != nil {
			persistNote = pErr.Error()
		}
	}

	log.Printf("[auth] login ok token_captured=%v persisted=%v", b.auth.Get() != "", persisted)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":  true,
		"token_captured": b.auth.Get() != "",
		"persisted":      persisted,
		"persist_note":   persistNote,
		"auth_response":  authResp,
		"connect_info":   connectResp,
	})
}

func (b *Bridge) handleRouterToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	tok := b.auth.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"token_loaded": tok != "",
		"token":        tok,
	})
}
