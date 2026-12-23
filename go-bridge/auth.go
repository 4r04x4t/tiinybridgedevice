package main

import (
	"context"
	"encoding/json"
	"errors"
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
	code, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/account/auth", tiinyAuthHost, payload)
	if err != nil {
		return 0, nil, err
	}
	if code >= http.StatusBadRequest {
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			b.noteDevicePassword(password, false)
		}
		return code, raw, nil
	}
	if parseDeviceAuthReply(raw).refused() {
		b.noteDevicePassword(password, false)
		return code, raw, errLoginRefused
	}
	b.noteDevicePassword(password, true)
	if tok := extractTokenFromJSON(raw); tok != "" {
		b.auth.Set(tok)
	}
	return code, raw, nil
}

// ensureAuthFromRequest may use only the bridge's configured password.
func (b *Bridge) ensureAuthFromRequest(ctx context.Context, _ *http.Request) {
	if b.auth.Get() != "" {
		return
	}
	_, _ = b.refreshTiinyAuth(ctx, "")
}

// authHoldTime keeps automatic sign-ins away from a device that answered that
// there were too many.
const authHoldTime = 15 * time.Minute

func (b *Bridge) refreshTiinyAuth(ctx context.Context, staleToken string) (bool, error) {
	password := b.savedDevicePassword()
	if password == "" {
		return false, nil
	}
	b.authRefreshMu.Lock()
	defer b.authRefreshMu.Unlock()
	current := b.auth.Get()
	if staleToken != "" && current != "" && current != staleToken {
		return true, nil
	}
	if b.savedPasswordWasRefused() {
		return false, nil
	}
	if time.Now().Before(b.authHoldUntil) {
		return false, nil
	}
	if !b.lastAuthRefresh.IsZero() && time.Since(b.lastAuthRefresh) < 30*time.Second {
		return false, nil
	}
	b.lastAuthRefresh = time.Now()
	status, _, err := b.loginWithPassword(ctx, password)
	if errors.Is(err, errLoginRefused) {
		return false, nil
	}
	if status == http.StatusTooManyRequests {
		b.authHoldUntil = time.Now().Add(authHoldTime)
	}
	return err == nil && status < http.StatusBadRequest && b.auth.Get() != "", err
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
	if errors.Is(err, errLoginRefused) {
		writeOpenAIError(w, http.StatusForbidden, "permission_error", "tiiny_login_refused", err.Error())
		return
	}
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

	dataState := b.openDataDiskAfterLogin(r.Context(), raw)
	connectResp := b.deviceConnectInfo(r.Context(), parseDeviceAuthReply(raw).DeviceID)

	persisted := false
	persistNote := ""
	if req.Persist {
		updates := map[string]string{"TIINY_PASSWORD": req.Password}
		if tok := b.auth.Get(); tok != "" {
			updates["TIINY_API_KEY"] = tok
		}
		ok, pErr := persistInitEnvVars(updates)
		persisted = ok
		if ok {
			b.rememberDevicePassword(req.Password)
		}
		if pErr != nil {
			persistNote = pErr.Error()
		}
	}

	log.Printf("[auth] login ok token_captured=%v persisted=%v data_state=%q", b.auth.Get() != "", persisted, dataState)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":  true,
		"token_captured": b.auth.Get() != "",
		"data_state":     dataState,
		"message":        loginMessage(dataState),
		"persisted":      persisted,
		"persist_note":   persistNote,
		"auth_response":  parseDeviceAccountInfo(raw),
		"connect_info":   connectResp,
	})
}

// openDataDiskAfterLogin unlocks the data disk when the sign-in reply says that
// it is locked, and returns its state ("" when the device reports none).
func (b *Bridge) openDataDiskAfterLogin(ctx context.Context, loginReply []byte) string {
	state := parseDeviceAuthReply(loginReply).DataState
	b.setDataState(state)
	if state != dataLocked && state != dataUnlocking {
		return state
	}
	unlocked, err := b.unlockDeviceData(ctx, b.auth.Get())
	if err != nil {
		log.Printf("[auth] unlocking the data disk failed: %v", err)
		return state
	}
	return unlocked
}

func loginMessage(dataState string) string {
	switch dataState {
	case dataLocked:
		return "The password was accepted, but the Tiiny's data disk stays locked, so models cannot start."
	case dataUnlocking:
		return "The password was accepted. The Tiiny is still unlocking its data disk."
	}
	return "The bridge is signed in to the Tiiny."
}

// deviceConnectInfo fetches the account info. Without the sign-in key in the
// body the device answers not_auth, whatever the Authorization header says.
func (b *Bridge) deviceConnectInfo(ctx context.Context, deviceID string) *deviceAccountInfo {
	body := map[string]string{"auth_key": b.auth.Get()}
	if deviceID != "" {
		body["device_id"] = deviceID
	}
	status, raw, err := b.callAuthService(ctx, "/api/v1/connect", body)
	if err != nil || status >= http.StatusBadRequest {
		return nil
	}
	return parseDeviceAccountInfo(raw)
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
