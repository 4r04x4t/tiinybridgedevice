package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
)

// sendAnthropicLocalChat sends the translated OpenAI chat body to the local
// upstream. An hf.co/ model goes through sendOpenWebUIChat, so it is signed
// for OpenWebUI (never with the device token) or not sent at all. It returns
// false when an Anthropic error reply has been written.
func (b *Bridge) sendAnthropicLocalChat(w http.ResponseWriter, r *http.Request, targetURL, targetHost, authKind string, body []byte) (*http.Response, bool) {
	if authKind == "openwebui" {
		resp, err := b.sendOpenWebUIChat(r.Context(), targetURL, targetHost, body)
		if err != nil {
			if detail := b.closedDiskDetail(http.StatusBadGateway); detail != "" {
				writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", detail, 0)
				return nil, false
			}
			if !writeHFSendErrorAnthropic(w, err) {
				writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 2)
			}
			return nil, false
		}
		return resp, true
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 0)
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	if targetHost != "" {
		req.Host = targetHost
	}
	b.applyUpstreamAuth(req, r)
	resp, err := b.httpClient.Do(req)
	if err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 2)
		return nil, false
	}
	return resp, true
}

// writeAnthropicUpstreamError answers an upstream error reply (status >= 400)
// in the Anthropic shape. An hf.co/ model's known errors get their clear
// message; other OpenWebUI errors carry the extracted detail, not raw JSON.
func writeAnthropicUpstreamError(w http.ResponseWriter, resp *http.Response, model, authKind string) {
	if resp.StatusCode == 529 || resp.StatusCode == http.StatusTooManyRequests {
		writeAnthropicError(w, resp.StatusCode, "overloaded_error", "upstream overloaded", 5)
		return
	}
	rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if authKind != "openwebui" {
		writeAnthropicError(w, resp.StatusCode, "api_error", string(rawErr), 0)
		return
	}
	if problem, ok := hfUpstreamProblem(model, resp.StatusCode, rawErr); ok {
		problem.writeAnthropic(w)
		return
	}
	writeAnthropicError(w, resp.StatusCode, "api_error", "OpenWebUI backend error: "+upstreamErrorDetail(rawErr), 0)
}

// sendOpenWebUIChat posts an OpenAI chat body to an hf.co/ model's OpenWebUI
// upstream, signed with the OpenWebUI session, and renews an expired session
// once. A backend failure is an *openWebUIAuthError or an
// *openWebUIUnavailableError; the request is then not sent.
func (b *Bridge) sendOpenWebUIChat(ctx context.Context, targetURL, host string, body []byte) (*http.Response, error) {
	resp, err := b.openWebUIChatAttempt(ctx, targetURL, host, body)
	if err != nil || !b.renewOpenWebUISession(ctx, resp) {
		return resp, err
	}
	_ = resp.Body.Close()
	return b.openWebUIChatAttempt(ctx, targetURL, host, body)
}

func (b *Bridge) openWebUIChatAttempt(ctx context.Context, targetURL, host string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if host != "" {
		req.Host = host
	}
	if err := b.applyOpenWebUIAuth(req); err != nil {
		return nil, err
	}
	resp, err := b.upstreamClient("openwebui").Do(req)
	if err != nil {
		return nil, openWebUITransportError("openwebui", err)
	}
	return resp, nil
}
