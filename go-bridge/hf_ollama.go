package main

import (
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

func openWebUIBaseURL(device *url.URL) *url.URL {
	return (&Bridge{}).openWebUIBase(device)
}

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

func writeOpenWebUICredAtomic(email, password string) error {
	if err := os.MkdirAll(openWebUICredDir, 0700); err != nil {
		return fmt.Errorf("create state dir %s: %w", openWebUICredDir, err)
	}
	credBytes, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return err
	}
	dst := openWebUICredFilePath()
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("open temp cred file: %w", err)
	}
	if _, err := f.Write(credBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write temp cred file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("fsync temp cred file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close temp cred file: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename cred file: %w", err)
	}
	return nil
}

func (b *Bridge) loadOpenWebUICreds() (string, string) {
	if strings.TrimSpace(b.cfg.OpenWebUIEmail) != "" && b.cfg.OpenWebUIPassword != "" {
		return strings.TrimSpace(b.cfg.OpenWebUIEmail), b.cfg.OpenWebUIPassword
	}
	if raw, err := os.ReadFile(openWebUICredFilePath()); err == nil {
		var saved struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if json.Unmarshal(raw, &saved) == nil && saved.Email != "" && saved.Password != "" {
			return saved.Email, saved.Password
		}
	}
	return "", ""
}

func (b *Bridge) rotateOpenWebUIBootstrap(ctx context.Context, base *url.URL) (string, string, error) {
	bEmail := strings.TrimSpace(b.cfg.OpenWebUIBootstrapEmail)
	bPass := b.cfg.OpenWebUIBootstrapPassword
	if bEmail == "" || bPass == "" {
		return "", "", &upstreamStatusError{status: http.StatusServiceUnavailable, message: "OpenWebUI credentials not configured (set OPENWEBUI_BOOTSTRAP_EMAIL/PASSWORD or OPENWEBUI_EMAIL/PASSWORD in secrets.env)"}
	}
	body, _ := json.Marshal(map[string]string{"email": bEmail, "password": bPass})
	status, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/auths/signin", base.Host, body)
	if err != nil || status >= 400 {
		return "", "", &upstreamStatusError{status: http.StatusBadGateway, message: "OpenWebUI bootstrap sign-in failed"}
	}
	var res struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Token == "" {
		return "", "", &upstreamStatusError{status: http.StatusBadGateway, message: "OpenWebUI bootstrap did not return token"}
	}
	rnd := make([]byte, 24)
	if _, err := rand.Read(rnd); err != nil {
		return "", "", &upstreamStatusError{status: http.StatusInternalServerError, message: "failed to generate random OpenWebUI password"}
	}
	newPass := hex.EncodeToString(rnd)

	// Persist the new credential BEFORE calling OpenWebUI password update to prevent lockout.
	if err := writeOpenWebUICredAtomic(bEmail, newPass); err != nil {
		recordAudit(nil, "openwebui_cred_rotate", "aborted", err.Error())
		return "", "", &upstreamStatusError{status: http.StatusInternalServerError, message: "aborted OpenWebUI rotation: " + err.Error()}
	}

	updBody, _ := json.Marshal(map[string]string{"password": bPass, "new_password": newPass})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, "/api/v1/auths/update/password", ""), strings.NewReader(string(updBody)))
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+res.Token)
	req.Header.Set("Content-Type", "application/json")
	uResp, uErr := b.httpClient.Do(req)
	if uErr != nil {
		// Keep the new credential on ambiguous network failure and alert.
		logEvent("error", "openwebui_cred", "password update request failed after writing cred; keeping new cred on disk", map[string]any{"err": uErr.Error()})
		recordAudit(nil, "openwebui_cred_rotate", "alert", uErr.Error())
		return bEmail, newPass, nil
	}
	_ = uResp.Body.Close()
	if uResp.StatusCode >= 400 {
		rollbackErr := writeOpenWebUICredAtomic(bEmail, bPass)
		var removeErr error
		if rollbackErr != nil {
			removeErr = os.Remove(openWebUICredFilePath())
		}
		message := fmt.Sprintf("password update rejected with HTTP %d; restored bootstrap credential", uResp.StatusCode)
		if rollbackErr != nil && removeErr == nil {
			message = fmt.Sprintf("password update rejected with HTTP %d; removed the rejected credential file", uResp.StatusCode)
		} else if rollbackErr != nil {
			message = fmt.Sprintf("password update rejected with HTTP %d; credential rollback and removal failed", uResp.StatusCode)
		}
		logEvent("error", "openwebui_cred", message, nil)
		recordAudit(nil, "openwebui_cred_rotate", "rejected", fmt.Sprintf("http=%d rollback_err=%v remove_err=%v", uResp.StatusCode, rollbackErr, removeErr))
		return "", "", &upstreamStatusError{status: uResp.StatusCode, message: message}
	}
	recordAudit(nil, "openwebui_cred_rotate", "ok", "")
	return bEmail, newPass, nil
}

func (b *Bridge) enforceOpenWebUILockdown(ctx context.Context, base *url.URL, tok string) {
	cfgBody, _ := json.Marshal(map[string]any{"ENABLE_SIGNUP": false, "DEFAULT_USER_ROLE": "pending"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, "/api/v1/auths/admin/config", ""), strings.NewReader(string(cfgBody)))
	if err != nil {
		return
	}
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := b.httpClient.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

func (b *Bridge) openWebUIToken(ctx context.Context, base *url.URL) (string, error) {
	b.owuiMu.Lock()
	cachedTok := b.owuiSessionToken
	b.owuiMu.Unlock()
	if cachedTok != "" {
		return cachedTok, nil
	}

	email, password := b.loadOpenWebUICreds()
	if email == "" || password == "" {
		var rErr error
		email, password, rErr = b.rotateOpenWebUIBootstrap(ctx, base)
		if rErr != nil {
			return "", rErr
		}
	}
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return "", err
	}
	status, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/auths/signin", base.Host, body)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		b.owuiMu.Lock()
		b.owuiAuthOK = false
		b.owuiMu.Unlock()
		return "", &upstreamStatusError{status: status, message: string(raw)}
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Token == "" {
		return "", &upstreamStatusError{status: http.StatusBadGateway, message: "OpenWebUI did not return an access token"}
	}
	b.owuiMu.Lock()
	b.owuiSessionToken = response.Token
	b.owuiAuthOK = true
	b.owuiMu.Unlock()
	b.enforceOpenWebUILockdown(ctx, base, response.Token)
	return response.Token, nil
}

type upstreamStatusError struct {
	status  int
	message string
}

func (err *upstreamStatusError) Error() string { return err.message }

func (b *Bridge) openWebUIRequest(r *http.Request, method, path string, body io.Reader) (*http.Response, error) {
	base := b.activeDeviceURL()
	if base == nil {
		return nil, &upstreamStatusError{status: http.StatusServiceUnavailable, message: "Control plane requires --device-ip or --wifi-ip"}
	}
	base = b.openWebUIBase(base)
	token, err := b.openWebUIToken(r.Context(), base)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(r.Context(), method, joinUpstreamURL(base, path, r.URL.RawQuery), body)
	if err != nil {
		return nil, err
	}
	req.Host = base.Host
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return b.httpClient.Do(req)
}

func writeOpenWebUIResponse(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		writeJSON(w, resp.StatusCode, json.RawMessage(normalizeErrorBytes(resp.StatusCode, raw)))
		return
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (b *Bridge) handleOllamaAPIError(w http.ResponseWriter, r *http.Request, method, path string, body io.Reader) {
	resp, err := b.openWebUIRequest(r, method, path, body)
	if err != nil {
		status := http.StatusBadGateway
		message := err.Error()
		var statusErr *upstreamStatusError
		if errors.As(err, &statusErr) {
			status = statusErr.status
			message = statusErr.message
		}
		writeJSON(w, status, map[string]any{"error": map[string]any{
			"message": message, "type": "server_error", "code": "openwebui_unreachable",
		}})
		return
	}
	writeOpenWebUIResponse(w, resp)
}

func normalizeOllamaHFModel(payload ollamaModelRequest) (string, error) {
	model := strings.TrimSpace(payload.Model)
	if model == "" && payload.HFURL != "" {
		normalized, err := normalizeHFURL(payload.HFURL)
		if err != nil {
			return "", err
		}
		parsed, err := url.Parse(normalized)
		if err != nil {
			return "", err
		}
		model = "hf.co/" + strings.Trim(parsed.Path, "/")
	}
	if strings.Contains(model, "huggingface.co/") || strings.HasPrefix(model, "hf.co/") {
		model = strings.TrimPrefix(model, "https://")
		model = strings.TrimPrefix(model, "hf.co/")
		model = strings.TrimPrefix(model, "huggingface.co/")
		if !strings.Contains(model, "/") {
			return "", errInvalidHFURL
		}
		model = "hf.co/" + strings.Trim(model, "/")
	}
	if strings.HasPrefix(model, "hf.co/") && !strings.Contains(model, ":") {
		if payload.Quant != "" {
			model += ":" + strings.TrimSpace(payload.Quant)
		}
	}
	if model == "" {
		return "", errInvalidHFURL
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
	_ = resp.Body.Close()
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
	if strings.HasPrefix(payload.Model, "hf.co/") {
		if res, _, err := b.resolveHFRepo(r.Context(), payload.Model, ""); err == nil {
			if res.Verdict == "needs_merge" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
					"message": res.Reason + " — run: " + res.RecommendedCmd,
					"type":    "invalid_request_error", "code": "sharded_gguf_unsupported",
				}})
				return
			}
			if res.Verdict == "unsupported" && strings.Contains(res.Reason, "exceed") {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
					"message": res.Reason,
					"type":    "invalid_request_error", "code": "model_too_large",
				}})
				return
			}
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
	b.handleOllamaAPIError(w, r, http.MethodPost, "/ollama/api/pull", strings.NewReader(string(body)))
}

func (b *Bridge) handleRouterHFOllamaDelete(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeOllamaModelRequest(w, r)
	if !ok {
		return
	}
	body, _ := json.Marshal(map[string]any{"model": payload.Model})
	b.handleOllamaAPIError(w, r, http.MethodDelete, "/ollama/api/delete", strings.NewReader(string(body)))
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
	b.handleOllamaAPIError(w, r, http.MethodPost, "/ollama/api/chat", strings.NewReader(string(body)))
}
