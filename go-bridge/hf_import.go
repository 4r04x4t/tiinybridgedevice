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

// maxImportErrorBytes bounds how much of a device error reply is read.
const maxImportErrorBytes = 256 * 1024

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
	status, raw, err := b.callDevice(r.Context(), base, method, path, tiinyAPIHost, body)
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

// openTiinyImport sends one import-API request to the device and logs in
// again once when the device answers 401. The reply body is not read here.
func (b *Bridge) openTiinyImport(r *http.Request, base *url.URL, path, rawQuery string, body []byte) (*http.Response, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	for attempt := 0; ; attempt++ {
		var requestBody io.Reader
		if body != nil {
			requestBody = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(r.Context(), method, joinUpstreamURL(base, path, rawQuery), requestBody)
		if err != nil {
			return nil, err
		}
		req.Host = tiinyAPIHost
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		staleToken := b.auth.Get()
		if staleToken != "" {
			req.Header.Set("Authorization", "Bearer "+staleToken)
		}
		resp, err := b.httpClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized || attempt > 0 {
			return resp, err
		}
		if refreshed, refreshErr := b.refreshTiinyAuth(r.Context(), staleToken); refreshErr != nil || !refreshed {
			return resp, nil
		}
		_ = resp.Body.Close()
	}
}

// beginTiinyImportStream returns the open device reply for a successful
// call. Every failure has already been answered; then ok is false.
func (b *Bridge) beginTiinyImportStream(w http.ResponseWriter, r *http.Request, path, rawQuery string, body []byte) (*http.Response, bool) {
	base := b.activeDeviceURL()
	if base == nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "invalid_request_error", "device_ip_not_configured", "Control plane requires --device-ip or --wifi-ip")
		return nil, false
	}
	resp, err := b.openTiinyImport(r, base, path, rawQuery, body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "tiiny_unreachable", err.Error())
		return nil, false
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxImportErrorBytes))
		_ = resp.Body.Close()
		writeJSON(w, resp.StatusCode, json.RawMessage(normalizeErrorBytes(resp.StatusCode, raw)))
		return nil, false
	}
	return resp, true
}

// relayTiinyImportStream copies the device reply to the client as it
// arrives. Nothing is buffered, so its size and duration do not matter.
func relayTiinyImportStream(w http.ResponseWriter, resp *http.Response) {
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = copyAndFlush(w, resp.Body)
}

func (b *Bridge) streamTiinyImportAPI(w http.ResponseWriter, r *http.Request, path string, body []byte) {
	resp, ok := b.beginTiinyImportStream(w, r, path, "", body)
	if !ok {
		return
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		relayTiinyImportStream(w, resp)
		return
	}
	// A JSON reply to an import call is a short verdict; the device reports
	// refusals as 200 with an error object, which clients must see as a failure.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "tiiny_unreachable", err.Error())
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
}

// streamTiinyImportEvents relays the import event feed. The device keeps it
// open while an import runs, so it is passed on with a flush per chunk
// instead of being collected in memory until the device closes it.
func (b *Bridge) streamTiinyImportEvents(w http.ResponseWriter, r *http.Request) {
	resp, ok := b.beginTiinyImportStream(w, r, "/api/v1/models/import/events", r.URL.RawQuery, nil)
	if !ok {
		return
	}
	defer resp.Body.Close()
	relayTiinyImportStream(w, resp)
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
		b.streamTiinyImportEvents(w, r)
		return
	}
	path := "/api/v1/models/import/" + kind
	b.callTiinyImportAPI(w, r, strings.TrimSuffix(path, "/"), nil)
}

func (b *Bridge) handleRouterHFImportStatus(w http.ResponseWriter, r *http.Request) {
	b.handleRouterHFImportMetadata(w, r)
}
