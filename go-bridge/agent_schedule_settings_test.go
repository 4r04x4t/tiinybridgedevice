package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// The router has no time zone data, so schedule times use a fixed offset.
func TestParseScheduleUTCOffset(t *testing.T) {
	good := []struct {
		raw     string
		seconds int
	}{
		{"", 0},
		{"+00:00", 0},
		{"-00:00", 0},
		{"+01:00", 3600},
		{" +02:00 ", 7200},
		{"-05:30", -(5*3600 + 30*60)},
		{"+05:45", 5*3600 + 45*60},
		{"+14:00", 14 * 3600},
		{"-12:00", -12 * 3600},
	}
	for _, tc := range good {
		loc, err := parseScheduleUTCOffset(tc.raw)
		if err != nil {
			t.Errorf("parseScheduleUTCOffset(%q) error: %v", tc.raw, err)
			continue
		}
		_, got := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC).In(loc).Zone()
		if got != tc.seconds {
			t.Errorf("parseScheduleUTCOffset(%q) offset = %d s, want %d", tc.raw, got, tc.seconds)
		}
	}
	for _, raw := range []string{"01:00", "+1:00", "+01", "+0100", "+15:00", "+14:30", "+01:60", "UTC", "+01:00:00", "+0a:00", "++1:00", "Europe/Budapest"} {
		if _, err := parseScheduleUTCOffset(raw); err == nil {
			t.Errorf("parseScheduleUTCOffset(%q) accepted a bad offset", raw)
		} else if !strings.Contains(err.Error(), "schedule-utc-offset") {
			t.Errorf("parseScheduleUTCOffset(%q) error does not name the flag: %v", raw, err)
		}
	}
}

// A bad offset stops the bridge at start, like a bad device address does.
func TestNewBridgeRefusesABadScheduleOffset(t *testing.T) {
	_, err := newBridge(Config{
		OpenAIUpstream:    "http://127.0.0.1:1/v1",
		AnthropicUp:       "http://127.0.0.1:1",
		OllamaUp:          "http://127.0.0.1:1",
		ScheduleUTCOffset: "+25:00",
	})
	if err == nil || !strings.Contains(err.Error(), "schedule-utc-offset") {
		t.Fatalf("newBridge with offset +25:00: err = %v, want a schedule-utc-offset error", err)
	}
}

func TestAgentSchedulerIsOffByDefault(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	if bridge.cfg.AgentScheduler {
		t.Fatal("agent scheduler is on without --agent-scheduler")
	}
}

func TestRouterSettingsPersistTheAgentScheduler(t *testing.T) {
	script := useShippedInitScript(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})

	rec := authTestRequest(bridge, http.MethodPost, "/router/settings", `{"agent_scheduler":true}`, "admin-token", lanTestRemoteAddr)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("POST /router/settings = %d %s", rec.Code, rec.Body.String())
	}
	if !bridge.agentSchedulerEnabled() {
		t.Fatal("the saved scheduler switch is not live")
	}
	saved, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "\nTIINY_AGENT_SCHEDULER=\"true\"\n") {
		t.Fatal("the init script does not carry the saved scheduler switch, so a restart turns it off")
	}
	rec = authTestRequest(bridge, http.MethodGet, "/router/settings", "", "admin-token", lanTestRemoteAddr)
	if !strings.Contains(rec.Body.String(), `"agent_scheduler":true`) {
		t.Fatalf("GET /router/settings does not show the scheduler: %s", rec.Body.String())
	}
}
