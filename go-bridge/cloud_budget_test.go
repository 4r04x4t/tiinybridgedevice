package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudBudgetStatsAndAlerts(t *testing.T) {
	t.Setenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET", "100")
	bridge := newRouteTestBridge(t, Config{ClientTokens: "codex=client-token:cloud=true"})
	var alerts []string
	bridge.bridgeAlertSink = func(name, message string) {
		alerts = append(alerts, name+": "+message)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.Header.Set("Authorization", "Bearer client-token")

	bridge.recordCloudUsage(request, 60, 19)
	if len(alerts) != 0 {
		t.Fatalf("alerts below threshold = %#v", alerts)
	}
	bridge.recordCloudUsage(request, 1, 0)
	bridge.recordCloudUsage(request, 0, 0)
	if len(alerts) != 1 || !strings.Contains(alerts[0], "80") {
		t.Fatalf("80%% alerts = %#v", alerts)
	}
	bridge.recordCloudUsage(request, 10, 10)
	bridge.recordCloudUsage(request, 0, 0)
	if len(alerts) != 2 || !strings.Contains(alerts[1], "100") {
		t.Fatalf("budget alerts = %#v", alerts)
	}

	// /stats needs a bridge token once one is configured.
	rec := authTestRequest(bridge, http.MethodGet, "/stats", "", "client-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	cloud, ok := payload["cloud"].(map[string]any)
	if !ok {
		t.Fatalf("cloud stats missing: %#v", payload)
	}
	if cloud["input_tokens"] != float64(71) ||
		cloud["output_tokens"] != float64(29) ||
		cloud["daily_budget"] != float64(100) ||
		cloud["remaining"] != float64(0) ||
		cloud["resets_at"] == "" {
		t.Fatalf("cloud stats = %#v", cloud)
	}
	clients, ok := payload["clients"].(map[string]any)
	if !ok {
		t.Fatalf("client stats missing: %#v", payload)
	}
	client, ok := clients["codex"].(map[string]any)
	if !ok || client["cloud_total_tokens"] != float64(100) {
		t.Fatalf("client cloud stats = %#v", clients["codex"])
	}
}
