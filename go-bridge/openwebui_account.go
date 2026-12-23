package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// GET/POST /router/openwebui-account lets the owner set the account the
// bridge signs in to the Tiiny's private OpenWebUI with (hf.co/ models),
// without ssh. The account is saved in secrets.env and applied at once. It
// wins over a credential rotated from the bootstrap login, because
// configuredOpenWebUICred is tried before the rotated file; clearing it
// falls back to that file and the bootstrap login again.

const (
	owuiEmailMaxBytes    = 254
	owuiPasswordMaxBytes = 128
	owuiLastErrMaxBytes  = 300
)

type openWebUIAccountRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Clear    bool   `json:"clear"`
	Test     bool   `json:"test"`
}

func (b *Bridge) handleRouterOpenWebUIAccount(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, b.openWebUIAccountStatus())
	case http.MethodPost:
		b.postOpenWebUIAccount(w, r)
	default:
		writeMethodNotAllowed(w, "GET, POST")
	}
}

// openWebUIAccountStatus never holds the password, only whether one is set.
func (b *Bridge) openWebUIAccountStatus() map[string]any {
	b.owuiMu.Lock()
	defer b.owuiMu.Unlock()
	return map[string]any{
		"email":            strings.TrimSpace(b.cfg.OpenWebUIEmail),
		"password_set":     b.cfg.OpenWebUIPassword != "",
		"signed_in":        b.owuiAuthOK,
		"openwebui_locked": b.owuiLockdownOK,
		"last_error":       b.owuiLastErr,
	}
}

func (b *Bridge) postOpenWebUIAccount(w http.ResponseWriter, r *http.Request) {
	var req openWebUIAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json",
			`send {"email","password"}, {"clear":true} or {"test":true}`)
		return
	}
	switch {
	case req.Test:
		b.resetOpenWebUISession(nil)
		b.answerOpenWebUISignIn(w, r, "tested", "The OpenWebUI sign-in failed: ")
	case req.Clear:
		b.clearOpenWebUIAccount(w, r)
	default:
		b.saveOpenWebUIAccount(w, r, req)
	}
}

func (b *Bridge) saveOpenWebUIAccount(w http.ResponseWriter, r *http.Request, req openWebUIAccountRequest) {
	if code, msg := validateOpenWebUIAccount(req.Email, req.Password); code != "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", code, msg)
		return
	}
	err := persistSecretsEnvFile(map[string]string{"OPENWEBUI_EMAIL": req.Email, "OPENWEBUI_PASSWORD": req.Password})
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "persist_failed", "could not save the account: "+err.Error())
		return
	}
	b.resetOpenWebUISession(func() { b.cfg.OpenWebUIEmail, b.cfg.OpenWebUIPassword = req.Email, req.Password })
	b.answerOpenWebUISignIn(w, r, "saved", "The OpenWebUI account was saved, but the sign-in failed: ")
}

func (b *Bridge) clearOpenWebUIAccount(w http.ResponseWriter, r *http.Request) {
	if err := removeSecretsEnvKeys("OPENWEBUI_EMAIL", "OPENWEBUI_PASSWORD"); err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "persist_failed", "could not remove the account: "+err.Error())
		return
	}
	b.resetOpenWebUISession(func() { b.cfg.OpenWebUIEmail, b.cfg.OpenWebUIPassword = "", "" })
	recordAudit(r, "openwebui_account", "cleared", "")
	writeJSON(w, http.StatusOK, b.openWebUIAccountStatus())
}

// answerOpenWebUISignIn signs in once now and answers the account status, or
// the reason in the OpenAI error shape. The audit record holds no values.
func (b *Bridge) answerOpenWebUISignIn(w http.ResponseWriter, r *http.Request, action, failPrefix string) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	_, err := b.openWebUISessionToken(ctx)
	if err == nil {
		recordAudit(r, "openwebui_account", action, "signin=ok")
		writeJSON(w, http.StatusOK, b.openWebUIAccountStatus())
		return
	}
	recordAudit(r, "openwebui_account", action, "signin=failed")
	problem, ok := openWebUISendProblem(err)
	if !ok {
		problem = hfProblem{http.StatusBadGateway, "server_error", "openwebui_auth_failed", err.Error()}
	}
	problem.message = failPrefix + problem.message
	problem.writeOpenAI(w)
}

// resetOpenWebUISession applies a change of the account (when apply is not
// nil) and forgets the session and the model list, so the next request signs
// in fresh. It waits for a sign-in in flight, so no old session lands after.
func (b *Bridge) resetOpenWebUISession(apply func()) {
	b.owuiSignInMu.Lock()
	b.owuiMu.Lock()
	if apply != nil {
		apply()
	}
	b.owuiSessionToken, b.owuiAuthOK, b.owuiOnBootstrap, b.owuiLastErr = "", false, false, ""
	b.owuiMu.Unlock()
	b.owuiSignInMu.Unlock()
	modelsCacheMu.Lock()
	modelsCacheUntil, modelsCacheBytes = time.Time{}, nil
	modelsCacheMu.Unlock()
}

// validateOpenWebUIAccount returns an error code and message, or "" when the
// values can be stored in secrets.env (a shell file, values in "...") as is.
func validateOpenWebUIAccount(email, password string) (string, string) {
	switch {
	case email == "" || len(email) > owuiEmailMaxBytes:
		return "invalid_openwebui_email", "email must be 1 to 254 bytes"
	case !secretsEnvSafe(email) || strings.ContainsAny(email, " \t"):
		return "invalid_openwebui_email", "email must not contain spaces, control characters, quotes, $, ` or \\"
	case password == "" || len(password) > owuiPasswordMaxBytes:
		return "invalid_openwebui_password", "password must be 1 to 128 bytes"
	case !secretsEnvSafe(password):
		return "invalid_openwebui_password", "password must not contain control characters, \", $, ` or \\, nor start or end with a space"
	}
	return "", ""
}

// secretsEnvSafe reports whether s needs no escaping in secrets.env. The
// account form accepts nothing else, so a line the owner reads or edits by
// hand holds the values as typed.
func secretsEnvSafe(s string) bool {
	if !utf8.ValidString(s) || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\"$`\\'") {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// openWebUIFailureText is the last sign-in error shown to the owner: short,
// one line. Sign-in errors carry OpenWebUI's reply, never the password.
func openWebUIFailureText(err error) string {
	if err == nil {
		return ""
	}
	var unavailable *openWebUIUnavailableError
	text := err.Error()
	if errors.As(err, &unavailable) {
		text = "OpenWebUI is not reachable: " + text
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > owuiLastErrMaxBytes {
		text = strings.ToValidUTF8(text[:owuiLastErrMaxBytes], "") + "..."
	}
	return text
}
