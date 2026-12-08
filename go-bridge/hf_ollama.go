package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	openWebUIPort     = "9891"
	openWebUIEmail    = ""
	openWebUIPassword = ""
)

func openWebUIBaseURL(device *url.URL) *url.URL {
	if device.Port() != "" && device.Port() != "80" {
		return device
	}
	base := *device
	base.Host = device.Hostname() + ":" + openWebUIPort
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

func (b *Bridge) openWebUIToken(ctx context.Context, base *url.URL) (string, error) {
	body, err := json.Marshal(map[string]string{"email": openWebUIEmail, "password": openWebUIPassword})
	if err != nil {
		return "", err
	}
	status, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/auths/signin", base.Host, body)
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
	base = openWebUIBaseURL(base)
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
	chatBody := map[string]any{"model": payload.Model, "messages": payload.Messages, "stream": payload.Stream}
	body, _ := json.Marshal(chatBody)
	b.handleOllamaAPIError(w, r, http.MethodPost, "/ollama/api/chat", strings.NewReader(string(body)))
}
