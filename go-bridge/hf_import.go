package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var errInvalidHFURL = errors.New("invalid HuggingFace URL")

const tiinyAPIHost = "api.tiiny"

func isTiinyImportPath(path string) bool {
	return path == "/api/v1/models/import/toolkits" ||
		path == "/api/v1/models/import/inspect" ||
		strings.HasPrefix(path, "/api/v1/models/import")
}

func normalizeHFURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if parsed.Scheme != "https" || (parsed.Host != "huggingface.co" && parsed.Host != "www.huggingface.co") {
		return "", errInvalidHFURL
	}
	parsed.Host = "huggingface.co"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func (b *Bridge) decodeHFImportBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil || len(raw) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "A JSON body containing hf_url is required",
			"type":    "invalid_request_error",
			"code":    "invalid_json",
		}})
		return nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "Invalid JSON body",
			"type":    "invalid_request_error",
			"code":    "invalid_json",
		}})
		return nil, false
	}
	hfURL, ok := payload["hf_url"].(string)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "A JSON body containing hf_url is required",
			"type":    "invalid_request_error",
			"code":    "invalid_json",
		}})
		return nil, false
	}
	normalized, err := normalizeHFURL(hfURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "hf_url must be an HTTPS huggingface.co owner/repository URL",
			"type":    "invalid_request_error",
			"code":    "invalid_hf_url",
		}})
		return nil, false
	}
	payload["hf_url"] = normalized
	encoded, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "Invalid JSON body",
			"type":    "invalid_request_error",
			"code":    "invalid_json",
		}})
		return nil, false
	}
	return encoded, true
}

func (b *Bridge) callTiinyImportAPI(w http.ResponseWriter, r *http.Request, path string, body []byte) {
	b.callTiinyImportAPIQuery(w, r, path, "", body)
}

func (b *Bridge) callTiinyImportAPIQuery(w http.ResponseWriter, r *http.Request, path, rawQuery string, body []byte) {
	base := b.activeDeviceURL()
	if base == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{
			"message": "Control plane requires --device-ip or --wifi-ip",
			"type":    "invalid_request_error",
			"code":    "device_ip_not_configured",
		}})
		return
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	status, raw, err := b.callDeviceQuery(r.Context(), base, method, path, rawQuery, tiinyAPIHost, body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{
			"message": err.Error(),
			"type":    "server_error",
			"code":    "tiiny_unreachable",
		}})
		return
	}
	if status >= 400 {
		writeJSON(w, status, json.RawMessage(normalizeErrorBytes(status, raw)))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (b *Bridge) streamTiinyImportAPI(w http.ResponseWriter, r *http.Request, path string, body []byte) {
	base := b.activeDeviceURL()
	if base == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{
			"message": "Control plane requires --device-ip or --wifi-ip",
			"type":    "invalid_request_error",
			"code":    "device_ip_not_configured",
		}})
		return
	}
	method := http.MethodGet
	var requestBody io.Reader
	if body != nil {
		method = http.MethodPost
		requestBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, joinUpstreamURL(base, path, ""), requestBody)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{
			"message": err.Error(), "type": "server_error", "code": "tiiny_unreachable",
		}})
		return
	}
	req.Host = tiinyAPIHost
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := b.auth.Get(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{
			"message": err.Error(), "type": "server_error", "code": "tiiny_unreachable",
		}})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		writeJSON(w, resp.StatusCode, json.RawMessage(normalizeErrorBytes(resp.StatusCode, raw)))
		return
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{
				"message": err.Error(), "type": "server_error", "code": "tiiny_unreachable",
			}})
			return
		}
		var payload struct {
			Error map[string]any `json:"error"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Error) == 0 {
			writeJSON(w, resp.StatusCode, json.RawMessage(raw))
			return
		}
		writeJSON(w, http.StatusConflict, json.RawMessage(raw))
		return
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (b *Bridge) handleRouterHFImportInspect(w http.ResponseWriter, r *http.Request) {
	body, ok := b.decodeHFImportBody(w, r)
	if !ok {
		return
	}
	b.streamTiinyImportAPI(w, r, "/api/v1/models/import/inspect", body)
}

func (b *Bridge) handleRouterHFImport(w http.ResponseWriter, r *http.Request) {
	body, ok := b.decodeHFImportBody(w, r)
	if !ok {
		return
	}
	b.streamTiinyImportAPI(w, r, "/api/v1/models/import", body)
}

func (b *Bridge) handleRouterHFImportToolkits(w http.ResponseWriter, r *http.Request) {
	b.callTiinyImportAPI(w, r, "/api/v1/models/import/toolkits", nil)
}

func (b *Bridge) handleRouterHFImportMetadata(w http.ResponseWriter, r *http.Request) {
	kind := strings.TrimPrefix(r.URL.Path, "/router/hf/import/")
	if kind == "jobs" {
		kind = ""
	}
	if kind == "events" {
		b.callTiinyImportAPIQuery(w, r, "/api/v1/models/import/events", r.URL.RawQuery, nil)
		return
	}
	path := "/api/v1/models/import/" + kind
	b.callTiinyImportAPI(w, r, strings.TrimSuffix(path, "/"), nil)
}

func (b *Bridge) handleRouterHFImportStatus(w http.ResponseWriter, r *http.Request) {
	b.handleRouterHFImportMetadata(w, r)
}
