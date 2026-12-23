package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const webAppStopWarning = "Stopping web apps ends their sessions and any unsaved work; they stay stopped until started again from the Tiiny. Stopping OpenWebUI disables hf.co models."

type stopWebAppsRequest struct {
	Apps             []string `json:"apps"`
	IncludeOpenWebUI bool     `json:"include_openwebui"`
	Confirm          bool     `json:"confirm"`
}

// planWebAppStop sorts the running web apps into those to stop and those left
// alone. A nil request (no list given) means every app except OpenWebUI; an
// empty list is a caller that selected nothing, so nothing is stopped.
func planWebAppStop(running, requested []string, includeOpenWebUI bool) (stop, protected, skipped []string) {
	runningSet := make(map[string]bool, len(running))
	for _, name := range running {
		runningSet[name] = true
	}
	seen := make(map[string]bool)
	candidates := requested
	if candidates == nil {
		candidates = running
	}
	for _, raw := range candidates {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if !runningSet[name] {
			skipped = append(skipped, name)
			continue
		}
		if isOpenWebUIApp(name) && (!includeOpenWebUI || len(requested) == 0) {
			protected = append(protected, name)
			continue
		}
		stop = append(stop, name)
	}
	return stop, protected, skipped
}

func decodeStopWebAppsRequest(r *http.Request) (stopWebAppsRequest, error) {
	var req stopWebAppsRequest
	if r.Method != http.MethodPost || r.Body == nil {
		return req, nil
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		return req, err
	}
	return req, nil
}

func (b *Bridge) handleRouterMemoryStopWebApps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "GET, POST")
		return
	}
	req, err := decodeStopWebAppsRequest(r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	running := b.runningWebApps(r.Context())
	stop, protected, skipped := planWebAppStop(running, req.Apps, req.IncludeOpenWebUI)
	if r.Method == http.MethodGet || !req.Confirm {
		writeJSON(w, http.StatusOK, map[string]any{
			"preview":    true,
			"would_stop": nonNil(stop),
			"protected":  nonNil(protected),
			"skipped":    nonNil(skipped),
			"warning":    webAppStopWarning,
		})
		return
	}
	stopped, failed := b.stopSelectedWebApps(r, stop)
	recordAudit(r, "admin_change", "ok", fmt.Sprintf("stopped=%d failed=%d", len(stopped), len(failed)))
	writeJSON(w, http.StatusOK, map[string]any{
		"stopped":   nonNil(stopped),
		"failed":    nonNil(failed),
		"skipped":   nonNil(skipped),
		"protected": nonNil(protected),
		"warning":   webAppStopWarning,
		"tiiny_ram": b.tiinyMemory(r.Context()),
	})
}

func (b *Bridge) stopSelectedWebApps(r *http.Request, apps []string) (stopped, failed []string) {
	for _, name := range apps {
		body, _ := json.Marshal(map[string]string{"app_container_name": name})
		if err := b.devicePost(r.Context(), "/api/v1/webapp/stop", body); err != nil {
			failed = append(failed, name)
			continue
		}
		stopped = append(stopped, name)
	}
	return stopped, failed
}
