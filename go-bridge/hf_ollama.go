package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const openWebUIPort = "9891"

func (b *Bridge) openWebUIBase(device *url.URL) *url.URL {
	if device.Port() != "" && device.Port() != "80" {
		return device
	}
	base := *device
	base.Host = net.JoinHostPort(device.Hostname(), b.ollamaPort())
	base.Path = ""
	return &base
}

type ollamaModelRequest struct {
	Model  string `json:"model"`
	HFURL  string `json:"hf_url"`
	Quant  string `json:"quantization"`
	Stream *bool  `json:"stream"`
	// SkipPreflight starts the pull even when the size check could not run.
	SkipPreflight bool `json:"skip_preflight"`
}

type ollamaChatRequest struct {
	Model    string           `json:"model"`
	HFURL    string           `json:"hf_url"`
	Quant    string           `json:"quantization"`
	Messages []map[string]any `json:"messages"`
	Stream   *bool            `json:"stream"`
}

var openWebUICredDir = "/etc/tiiny-bridge/state"

func openWebUICredFilePath() string {
	return filepath.Join(openWebUICredDir, "openwebui.cred")
}

// openWebUICred is the stored admin credential. While a rotation is unsettled
// it holds both the password that worked last and the one OpenWebUI was asked
// to switch to; the next successful sign-in decides which of them survives.
type openWebUICred struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Pending  string `json:"pending_password,omitempty"`
}

var (
	openWebUIRotateTimeout       = 45 * time.Second
	openWebUIRotateRetryInterval = 15 * time.Minute
)

func writeOpenWebUICred(cred openWebUICred) error {
	credBytes, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	return writeFileAtomic(openWebUICredFilePath(), credBytes, 0600)
}

func readOpenWebUICred() (openWebUICred, bool) {
	var saved openWebUICred
	raw, err := os.ReadFile(openWebUICredFilePath())
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return openWebUICred{}, false
	}
	return saved, saved.Email != "" && (saved.Password != "" || saved.Pending != "")
}

func (b *Bridge) configuredOpenWebUICred() (openWebUICred, bool) {
	// The WebUI can replace the account at run time (setOpenWebUIAccount).
	b.owuiMu.Lock()
	defer b.owuiMu.Unlock()
	email := strings.TrimSpace(b.cfg.OpenWebUIEmail)
	return openWebUICred{Email: email, Password: b.cfg.OpenWebUIPassword}, email != "" && b.cfg.OpenWebUIPassword != ""
}

func (b *Bridge) bootstrapOpenWebUICred() (openWebUICred, bool) {
	email := strings.TrimSpace(b.cfg.OpenWebUIBootstrapEmail)
	password := b.cfg.OpenWebUIBootstrapPassword
	return openWebUICred{Email: email, Password: password}, email != "" && password != ""
}

// isDefiniteAuthRejection reports whether OpenWebUI clearly refused the
// request. Anything else (transport errors, 5xx, timeouts, rate limits) says
// nothing about which password is in force.
func isDefiniteAuthRejection(status int) bool {
	return status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// openWebUISignInReplyBytes caps a sign-in reply; a real one is a few
// hundred bytes.
const openWebUISignInReplyBytes = 64 * 1024

// openWebUIPostJSON posts body to OpenWebUI without any Authorization header.
// It deliberately does not use callDevice: that helper signs every request
// with the Tiiny device token and logs in to the device again on a 401, and
// the device token must never reach OpenWebUI.
func (b *Bridge) openWebUIPostJSON(ctx context.Context, base *url.URL, path string, body []byte) (int, []byte, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, deviceCallTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, path, ""), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Host = base.Host
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, openWebUISignInReplyBytes+1))
	if err == nil && len(raw) > openWebUISignInReplyBytes {
		return 0, nil, fmt.Errorf("OpenWebUI reply exceeded %d bytes", openWebUISignInReplyBytes)
	}
	return resp.StatusCode, raw, err
}

func (b *Bridge) openWebUISignInOnce(ctx context.Context, base *url.URL, email, password string) (string, error) {
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return "", err
	}
	status, raw, err := b.openWebUIPostJSON(ctx, base, "/api/v1/auths/signin", body)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", &upstreamStatusError{status: status, message: string(raw)}
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Token == "" {
		return "", &upstreamStatusError{status: http.StatusBadGateway, message: "OpenWebUI did not return an access token"}
	}
	return response.Token, nil
}

func (b *Bridge) updateOpenWebUIPassword(ctx context.Context, base *url.URL, token, current, next string) (int, error) {
	updBody, err := json.Marshal(map[string]string{"password": current, "new_password": next})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, "/api/v1/auths/update/password", ""), bytes.NewReader(updBody))
	if err != nil {
		return 0, err
	}
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func newOpenWebUIPassword() (string, error) {
	rnd := make([]byte, 24)
	if _, err := rand.Read(rnd); err != nil {
		return "", err
	}
	return hex.EncodeToString(rnd), nil
}

// rotateOpenWebUIBootstrap replaces the bootstrap password with a random one.
// It returns the credential to try next; the credential file keeps the
// previous and the pending password until a sign-in proves one of them.
func (b *Bridge) rotateOpenWebUIBootstrap(ctx context.Context, base *url.URL) (string, string, error) {
	boot, ok := b.bootstrapOpenWebUICred()
	if !ok {
		return "", "", &upstreamStatusError{status: http.StatusServiceUnavailable, message: "OpenWebUI credentials not configured (set OPENWEBUI_BOOTSTRAP_EMAIL/PASSWORD or OPENWEBUI_EMAIL/PASSWORD in secrets.env)"}
	}
	// The caller is usually an HTTP request whose client may hang up at any
	// moment. A rotation cut off between writing the file and changing the
	// password leaves the two out of step, so it runs on its own deadline.
	rotateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openWebUIRotateTimeout)
	defer cancel()
	token, err := b.openWebUISignInOnce(rotateCtx, base, boot.Email, boot.Password)
	if err != nil {
		return "", "", &upstreamStatusError{status: http.StatusBadGateway, message: "OpenWebUI bootstrap sign-in failed"}
	}
	newPass, err := newOpenWebUIPassword()
	if err != nil {
		return "", "", &upstreamStatusError{status: http.StatusInternalServerError, message: "failed to generate random OpenWebUI password"}
	}
	// Persist the pending password BEFORE asking OpenWebUI to adopt it, so a
	// crash in between can never lose the only copy.
	if err := writeOpenWebUICred(openWebUICred{Email: boot.Email, Password: boot.Password, Pending: newPass}); err != nil {
		recordAudit(nil, "openwebui_cred_rotate", "aborted", err.Error())
		return "", "", &upstreamStatusError{status: http.StatusInternalServerError, message: "aborted OpenWebUI rotation: " + err.Error()}
	}
	status, err := b.updateOpenWebUIPassword(rotateCtx, base, token, boot.Password, newPass)
	return settleOpenWebUIRotation(boot, newPass, status, err)
}

func settleOpenWebUIRotation(boot openWebUICred, newPass string, status int, updateErr error) (string, string, error) {
	if updateErr != nil || (status >= 400 && !isDefiniteAuthRejection(status)) {
		// The change may or may not have been applied: keep both passwords.
		detail := fmt.Sprintf("http=%d", status)
		if updateErr != nil {
			detail = updateErr.Error()
		}
		logEvent("error", "openwebui_cred", "password update outcome unknown; keeping the previous and the pending password", map[string]any{"detail": detail})
		recordAudit(nil, "openwebui_cred_rotate", "alert", detail)
		return boot.Email, newPass, nil
	}
	if status >= 400 {
		message := fmt.Sprintf("password update rejected with HTTP %d; staying on the bootstrap credential", status)
		// A failed rewrite is harmless: the file then still lists the
		// bootstrap password next to the pending one that will not work.
		rollbackErr := writeOpenWebUICred(boot)
		logEvent("error", "openwebui_cred", message, nil)
		recordAudit(nil, "openwebui_cred_rotate", "rejected", fmt.Sprintf("http=%d rollback_err=%v", status, rollbackErr))
		return "", "", &upstreamStatusError{status: status, message: message}
	}
	recordAudit(nil, "openwebui_cred_rotate", "ok", "")
	return boot.Email, newPass, nil
}

// openWebUIAdminConfigPath is OpenWebUI's admin settings endpoint. Its POST
// replaces the whole config object and refuses a body that lacks a field.
const openWebUIAdminConfigPath = "/api/v1/auths/admin/config"

// maxOpenWebUIAdminConfigBytes bounds the admin config reply (a few KiB).
const maxOpenWebUIAdminConfigBytes = 64 * 1024

// enforceOpenWebUILockdown turns off OpenWebUI sign-ups after a fresh
// sign-in. A failure is logged, audited and shown on /health
// (openwebui_locked: false); the next fresh sign-in tries again.
func (b *Bridge) enforceOpenWebUILockdown(ctx context.Context, base *url.URL, tok string) {
	err := b.applyOpenWebUILockdown(ctx, base, tok)
	b.owuiMu.Lock()
	b.owuiLockdownOK = err == nil
	b.owuiMu.Unlock()
	if err != nil {
		logEvent("error", "openwebui_lockdown", "could not turn off OpenWebUI sign-ups", map[string]any{"err": err.Error()})
		recordAudit(nil, "openwebui_lockdown", "failed", err.Error())
	}
}

// applyOpenWebUILockdown reads the current admin config, changes only the
// sign-up fields and sends the whole object back.
func (b *Bridge) applyOpenWebUILockdown(ctx context.Context, base *url.URL, tok string) error {
	status, raw, err := b.openWebUIAdminConfig(ctx, base, tok, http.MethodGet, nil)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("reading the admin config: HTTP %d", status)
	}
	var config map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // send numbers back exactly as OpenWebUI gave them
	if err := decoder.Decode(&config); err != nil || config == nil {
		return fmt.Errorf("reading the admin config: not a JSON object")
	}
	config["ENABLE_SIGNUP"] = false
	config["DEFAULT_USER_ROLE"] = "pending"
	body, err := json.Marshal(config)
	if err != nil {
		return err
	}
	status, raw, err = b.openWebUIAdminConfig(ctx, base, tok, http.MethodPost, body)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("saving the admin config: HTTP %d", status)
	}
	return checkOpenWebUILockdownEcho(raw)
}

// checkOpenWebUILockdownEcho rejects a reply that still reports sign-ups on.
// A reply without the field says nothing either way and is accepted.
func checkOpenWebUILockdownEcho(raw []byte) error {
	var echoed struct {
		EnableSignup *bool `json:"ENABLE_SIGNUP"`
	}
	if json.Unmarshal(raw, &echoed) == nil && echoed.EnableSignup != nil && *echoed.EnableSignup {
		return fmt.Errorf("OpenWebUI still reports sign-ups enabled")
	}
	return nil
}

func (b *Bridge) openWebUIAdminConfig(ctx context.Context, base *url.URL, tok, method string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, joinUpstreamURL(base, openWebUIAdminConfigPath, ""), reader)
	if err != nil {
		return 0, nil, err
	}
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenWebUIAdminConfigBytes))
	return resp.StatusCode, raw, err
}

// cachedOpenWebUIToken returns the session token and whether it can be used
// as is. A token obtained with the bootstrap login stops being enough once
// the next rotation attempt is due.
func (b *Bridge) cachedOpenWebUIToken() (string, bool) {
	b.owuiMu.Lock()
	defer b.owuiMu.Unlock()
	rotationDue := b.owuiOnBootstrap && !time.Now().Before(b.owuiRotateAfter)
	return b.owuiSessionToken, b.owuiSessionToken != "" && !rotationDue
}

func (b *Bridge) openWebUIToken(ctx context.Context, base *url.URL) (string, error) {
	if cachedTok, usable := b.cachedOpenWebUIToken(); usable {
		return cachedTok, nil
	}

	// One sign-in at a time: two concurrent first uses would each rotate the
	// bootstrap password and overwrite each other's pending credential.
	b.owuiSignInMu.Lock()
	defer b.owuiSignInMu.Unlock()
	cachedTok, usable := b.cachedOpenWebUIToken()
	if usable {
		return cachedTok, nil
	}

	token, err := b.openWebUISignIn(ctx, base)
	if err != nil && cachedTok != "" {
		// Only the rotation retry failed; the session in use is unaffected.
		return cachedTok, nil
	}
	var statusErr *upstreamStatusError
	b.owuiMu.Lock()
	b.owuiLastErr = openWebUIFailureText(err)
	if err == nil {
		b.owuiSessionToken = token
		b.owuiAuthOK = true
	} else if errors.As(err, &statusErr) {
		b.owuiAuthOK = false
	}
	b.owuiMu.Unlock()
	if err != nil {
		return "", err
	}
	b.enforceOpenWebUILockdown(ctx, base, token)
	return token, nil
}

// openWebUISignIn must run under owuiSignInMu.
func (b *Bridge) openWebUISignIn(ctx context.Context, base *url.URL) (string, error) {
	if cred, ok := b.configuredOpenWebUICred(); ok {
		return b.openWebUISignInOnce(ctx, base, cred.Email, cred.Password)
	}
	cred, stored := readOpenWebUICred()
	if !stored || b.openWebUIRotationDue(cred) {
		_, _, rotateErr := b.rotateOpenWebUIBootstrap(ctx, base)
		b.owuiMu.Lock()
		b.owuiRotateAfter = time.Now().Add(openWebUIRotateRetryInterval)
		b.owuiMu.Unlock()
		if cred, stored = readOpenWebUICred(); !stored {
			if rotateErr == nil {
				rotateErr = &upstreamStatusError{status: http.StatusInternalServerError, message: "OpenWebUI credential file is missing after rotation"}
			}
			return "", rotateErr
		}
	}
	token, proven, err := b.openWebUISignInAny(ctx, base, cred)
	if err != nil {
		return "", err
	}
	b.settleOpenWebUICred(cred, proven)
	return token, nil
}

// openWebUIRotationDue reports whether the stored credential is still the
// bootstrap login and enough time has passed since the last attempt.
func (b *Bridge) openWebUIRotationDue(cred openWebUICred) bool {
	boot, ok := b.bootstrapOpenWebUICred()
	if !ok || cred.Pending != "" || cred.Email != boot.Email || cred.Password != boot.Password {
		return false
	}
	b.owuiMu.Lock()
	defer b.owuiMu.Unlock()
	return !time.Now().Before(b.owuiRotateAfter)
}

// openWebUISignInAny tries the pending password, then the previous one, then
// the bootstrap login. Only a definite rejection moves on to the next
// candidate; an unclear failure must not be read as "wrong password".
func (b *Bridge) openWebUISignInAny(ctx context.Context, base *url.URL, cred openWebUICred) (string, openWebUICred, error) {
	candidates := []openWebUICred{{Email: cred.Email, Password: cred.Pending}, {Email: cred.Email, Password: cred.Password}}
	if boot, ok := b.bootstrapOpenWebUICred(); ok {
		candidates = append(candidates, boot)
	}
	var lastErr error
	tried := map[openWebUICred]bool{}
	for _, candidate := range candidates {
		if candidate.Password == "" || tried[candidate] {
			continue
		}
		tried[candidate] = true
		token, err := b.openWebUISignInOnce(ctx, base, candidate.Email, candidate.Password)
		if err == nil {
			return token, candidate, nil
		}
		var statusErr *upstreamStatusError
		if !errors.As(err, &statusErr) || !isDefiniteAuthRejection(statusErr.status) {
			return "", openWebUICred{}, err
		}
		lastErr = err
	}
	return "", openWebUICred{}, lastErr
}

// settleOpenWebUICred records the credential a sign-in has just proven and
// notes whether the bridge is still on the bootstrap login.
func (b *Bridge) settleOpenWebUICred(stored, proven openWebUICred) {
	if stored != proven {
		if err := writeOpenWebUICred(proven); err != nil {
			logEvent("error", "openwebui_cred", "could not record the proven credential", map[string]any{"err": err.Error()})
		}
	}
	boot, ok := b.bootstrapOpenWebUICred()
	b.owuiMu.Lock()
	b.owuiOnBootstrap = ok && proven == boot
	b.owuiMu.Unlock()
}

type upstreamStatusError struct {
	status  int
	message string
}

func (err *upstreamStatusError) Error() string { return err.message }

// dropRejectedOpenWebUIToken forgets the cached session token when OpenWebUI
// refused it (the service restarted, the session expired or was revoked), so
// the next call signs in again instead of failing until the bridge restarts.
func (b *Bridge) dropRejectedOpenWebUIToken(resp *http.Response) bool {
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return false
	}
	b.owuiMu.Lock()
	// A concurrent request may already hold a newer token: keep that one.
	if resp.Request == nil || resp.Request.Header.Get("Authorization") == "Bearer "+b.owuiSessionToken {
		b.owuiSessionToken = ""
	}
	b.owuiMu.Unlock()
	return true
}

// renewOpenWebUISession reports whether resp was an authentication refusal
// that a fresh sign-in has repaired, i.e. whether sending the request once
// more can succeed. resp is left open for the caller.
func (b *Bridge) renewOpenWebUISession(ctx context.Context, resp *http.Response) bool {
	if !b.dropRejectedOpenWebUIToken(resp) {
		return false
	}
	base := b.activeDeviceURL()
	if base == nil {
		return false
	}
	token, err := b.openWebUIToken(ctx, b.openWebUIBase(base))
	return err == nil && resp.Request != nil && resp.Request.Header.Get("Authorization") != "Bearer "+token
}

// applyOpenWebUIAuth signs req with the OpenWebUI session token, starting the
// OpenWebUI webapp first when it is down. Unlike the device-token path of
// applyTargetAuth it has no fallback: the device token must not reach
// OpenWebUI, so a failed sign-in fails the request instead.
func (b *Bridge) applyOpenWebUIAuth(req *http.Request) error {
	token, err := b.openWebUISessionToken(req.Context())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// openWebUISessionToken returns an OpenWebUI session, starting the webapp and
// signing in when needed. Its errors are classified (unavailable or auth).
func (b *Bridge) openWebUISessionToken(ctx context.Context) (string, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return "", &openWebUIUnavailableError{err: errors.New("no Tiiny address is configured (--device-ip or --wifi-ip)")}
	}
	if err := b.ensureOpenWebUIRunning(ctx); err != nil {
		return "", &openWebUIUnavailableError{err: err}
	}
	token, err := b.openWebUIToken(ctx, b.openWebUIBase(base))
	if err != nil {
		return "", classifyOpenWebUIError(err)
	}
	return token, nil
}

// openWebUIAuthError says the bridge could not get an OpenWebUI session for a
// request, so the request was not sent.
type openWebUIAuthError struct{ err error }

func (e *openWebUIAuthError) Error() string {
	return "The bridge could not sign in to the Tiiny's OpenWebUI backend, which serves hf.co/ models: " +
		e.err.Error() + ". Check the OPENWEBUI_EMAIL/OPENWEBUI_PASSWORD (or OPENWEBUI_BOOTSTRAP_*) " +
		"credentials in the bridge secrets and openwebui_auth_ok in GET /health."
}

func (e *openWebUIAuthError) Unwrap() error { return e.err }

// openWebUIRequest sends one request to the OpenWebUI backend and renews an
// expired session once. A sign-in failure comes back classified, so that no
// caller can take OpenWebUI's own 401 for the reply to the request.
func (b *Bridge) openWebUIRequest(r *http.Request, method, path string, body []byte) (*http.Response, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return nil, classifyOpenWebUIError(&upstreamStatusError{status: http.StatusServiceUnavailable, message: "Control plane requires --device-ip or --wifi-ip"})
	}
	base = b.openWebUIBase(base)
	resp, err := b.openWebUIAttempt(r, base, method, path, body)
	if err != nil || !b.renewOpenWebUISession(r.Context(), resp) {
		return resp, err
	}
	_ = resp.Body.Close()
	return b.openWebUIAttempt(r, base, method, path, body)
}

func (b *Bridge) openWebUIAttempt(r *http.Request, base *url.URL, method, path string, body []byte) (*http.Response, error) {
	token, err := b.openWebUIToken(r.Context(), base)
	if err != nil {
		return nil, classifyOpenWebUIError(err)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, joinUpstreamURL(base, path, r.URL.RawQuery), reader)
	if err != nil {
		return nil, err
	}
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return b.upstreamClient("openwebui").Do(req)
}

func writeOpenWebUIResponse(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	if freed := resp.Header.Get(hfFreedHeader); freed != "" {
		w.Header().Set(hfFreedHeader, freed)
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		writeJSON(w, resp.StatusCode, json.RawMessage(normalizeErrorBytes(resp.StatusCode, raw)))
		return
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	// Pull and chat answer with NDJSON progress streams; flush each chunk so
	// the client sees the headers and every line while Ollama still works.
	_, _ = copyAndFlush(w, resp.Body)
}

func (b *Bridge) handleOllamaAPIError(w http.ResponseWriter, r *http.Request, method, path string, body []byte) {
	resp, err := b.openWebUIRequest(r, method, path, body)
	if err != nil {
		writeOpenWebUIError(w, err)
		return
	}
	writeOpenWebUIResponse(w, resp)
}

func writeOpenWebUIError(w http.ResponseWriter, err error) {
	writeHFStateError(w, openWebUITransportError("openwebui", err))
}

func normalizeOllamaHFModel(payload ollamaModelRequest) (string, error) {
	model := strings.TrimSpace(payload.Model)
	fromURL := model == ""
	if fromURL {
		model = strings.TrimSpace(payload.HFURL)
	}
	repo, quant, ok := parseHFReference(model)
	switch {
	case model == "":
		return "", errInvalidHFURL
	case !ok && (fromURL || looksLikeHFReference(model)):
		return "", errInvalidHFURL
	case !ok:
		return model, nil
	}
	model = "hf.co/" + repo
	if quant == "" {
		quant = strings.TrimSpace(payload.Quant)
	}
	if !strings.Contains(repo, ":") && quant != "" {
		model += ":" + quant
	}
	return model, nil
}

func decodeOllamaModelRequest(w http.ResponseWriter, r *http.Request) (ollamaModelRequest, bool) {
	var payload ollamaModelRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &payload)
	}
	if err != nil || (strings.TrimSpace(payload.Model) == "" && strings.TrimSpace(payload.HFURL) == "") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "A JSON body containing model or hf_url is required",
			"type":    "invalid_request_error", "code": "invalid_json",
		}})
		return payload, false
	}
	model, err := normalizeOllamaHFModel(payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "model must be an Ollama model or hf.co/owner/repository reference",
			"type":    "invalid_request_error", "code": "invalid_model",
		}})
		return payload, false
	}
	payload.Model = model
	return payload, true
}

func (b *Bridge) probeOpenWebUI(ctx context.Context, owuiBase *url.URL) bool {
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, joinUpstreamURL(owuiBase, "/ollama/api/tags", ""), nil)
	if err != nil {
		return false
	}
	req.Host = owuiBase.Host
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false
	}
	drainAndClose(resp.Body)
	return resp.StatusCode < 500
}

func (b *Bridge) ensureOpenWebUIRunning(ctx context.Context) error {
	base := b.activeDeviceURL()
	if base == nil || strings.HasPrefix(base.Host, "127.0.0.1:") {
		return nil
	}
	b.owuiMu.Lock()
	if time.Now().Before(b.owuiKnownUp) {
		b.owuiMu.Unlock()
		return nil
	}
	if ch := b.owuiStarting; ch != nil {
		b.owuiMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		b.owuiMu.Lock()
		up := time.Now().Before(b.owuiKnownUp)
		b.owuiMu.Unlock()
		if up {
			return nil
		}
		return &upstreamStatusError{status: http.StatusServiceUnavailable, message: "OpenWebUI is starting; retry shortly"}
	}
	ch := make(chan struct{})
	b.owuiStarting = ch
	b.owuiMu.Unlock()

	defer func() {
		b.owuiMu.Lock()
		b.owuiStarting = nil
		close(ch)
		b.owuiMu.Unlock()
	}()

	owuiBase := b.openWebUIBase(base)
	if b.probeOpenWebUI(ctx, owuiBase) {
		b.owuiMu.Lock()
		b.owuiKnownUp = time.Now().Add(30 * time.Second)
		b.owuiMu.Unlock()
		return nil
	}

	status, _, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/webapp/start", base.Host, []byte(`{"app_container_name":"wa-openwebui"}`))
	if err != nil || status >= 400 {
		return &upstreamStatusError{status: http.StatusServiceUnavailable, message: "OpenWebUI failed to start"}
	}
	for _, wait := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second} {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		if b.probeOpenWebUI(ctx, owuiBase) {
			b.owuiMu.Lock()
			b.owuiKnownUp = time.Now().Add(30 * time.Second)
			b.owuiMu.Unlock()
			return nil
		}
	}
	return &upstreamStatusError{status: http.StatusServiceUnavailable, message: "OpenWebUI is starting; retry shortly"}
}

func (b *Bridge) handleRouterHFOllamaStatus(w http.ResponseWriter, r *http.Request) {
	b.handleOllamaAPIError(w, r, http.MethodGet, "/ollama/api/tags", nil)
}

func (b *Bridge) handleRouterHFOllamaModels(w http.ResponseWriter, r *http.Request) {
	b.handleOllamaAPIError(w, r, http.MethodGet, "/ollama/api/tags", nil)
}

func (b *Bridge) handleRouterHFOllamaPull(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeOllamaModelRequest(w, r)
	if !ok {
		return
	}
	skipped := ""
	if strings.HasPrefix(payload.Model, "hf.co/") && !payload.SkipPreflight {
		var problem *hfPullProblem
		skipped, problem = b.runHFPullPreflight(r.Context(), payload.Model)
		if problem != nil {
			writeOpenAIError(w, problem.status, "invalid_request_error", problem.code, problem.message)
			return
		}
	}
	if err := b.ensureOpenWebUIRunning(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "openwebui_starting"}})
		return
	}
	if payload.Stream == nil {
		stream := true
		payload.Stream = &stream
	}
	body, _ := json.Marshal(map[string]any{"model": payload.Model, "stream": *payload.Stream})
	if skipped != "" {
		b.forwardPullWithPreflightNote(w, r, body, *payload.Stream, skipped)
		return
	}
	b.handleOllamaAPIError(w, r, http.MethodPost, "/ollama/api/pull", body)
}

func (b *Bridge) handleRouterHFOllamaDelete(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeOllamaModelRequest(w, r)
	if !ok {
		return
	}
	body, _ := json.Marshal(map[string]any{"model": payload.Model})
	b.handleOllamaAPIError(w, r, http.MethodDelete, "/ollama/api/delete", body)
}

func (b *Bridge) handleRouterHFOllamaChat(w http.ResponseWriter, r *http.Request) {
	var payload ollamaChatRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "Unable to read chat request", "type": "invalid_request_error", "code": "invalid_request",
		}})
		return
	}
	if b.refuseTooManyJSONValues(w, r, raw) {
		return
	}
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Messages) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "A JSON body with model and messages is required", "type": "invalid_request_error", "code": "invalid_json",
		}})
		return
	}
	model, err := normalizeOllamaHFModel(ollamaModelRequest{Model: payload.Model, HFURL: payload.HFURL, Quant: payload.Quant})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "model must be an Ollama model or hf.co/owner/repository reference",
			"type":    "invalid_request_error", "code": "invalid_model",
		}})
		return
	}
	payload.Model = model
	if err := b.ensureOpenWebUIRunning(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": err.Error(), "type": "server_error", "code": "openwebui_starting"}})
		return
	}
	chatBody := map[string]any{"model": payload.Model, "messages": payload.Messages, "stream": payload.Stream}
	body, _ := json.Marshal(chatBody)
	b.handleOllamaAPIError(w, r, http.MethodPost, "/ollama/api/chat", body)
}
