package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func eventAgent(name string, events ...string) AgentDefinition {
	def := AgentDefinition{Name: name, MaxSteps: 2}
	for _, event := range events {
		def.Triggers = append(def.Triggers, "event:"+event)
	}
	return def
}

func runsWithTrigger(b *Bridge, agent, trigger string) []ScheduledAgentRun {
	var out []ScheduledAgentRun
	for _, run := range scheduledRunsOf(b, agent) {
		if run.Trigger == trigger {
			out = append(out, run)
		}
	}
	return out
}

type probeResult struct {
	usb, wifi bool
	event     string
}

// The device counts as down only after it was seen and then missed three
// probes in a row on every link; each incident has its own name.
func TestDeviceEventsFollowTheProbeResults(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1"})
	steps := []probeResult{
		{false, false, ""}, {false, false, ""}, {false, false, ""}, // booting: never seen
		{true, false, ""}, // first contact is the baseline
		{false, false, ""}, {false, false, ""},
		{false, false, "device_down"},
		{false, false, ""}, // still down: no second event
		{true, false, "device_up"},
		{false, false, ""}, {false, false, ""},
		{false, false, "device_down"},
	}
	var incidents []string
	for i, step := range steps {
		event, _, incident := bridge.applyTransportProbe(step.usb, step.wifi)
		if event != step.event {
			t.Fatalf("probe %d (usb=%v wifi=%v): event %q, want %q", i, step.usb, step.wifi, event, step.event)
		}
		if event == "device_down" {
			incidents = append(incidents, incident)
		}
	}
	if len(incidents) != 2 || incidents[0] == incidents[1] {
		t.Fatalf("device_down incidents = %v, want two different names", incidents)
	}
}

func newFailoverServers(t *testing.T) (usbURL, wifiURL string, usbUp *atomic.Bool) {
	t.Helper()
	usbUp = &atomic.Bool{}
	usbUp.Store(true)
	usb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !usbUp.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(usb.Close)
	wifi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(wifi.Close)
	return strings.TrimPrefix(usb.URL, "http://"), strings.TrimPrefix(wifi.URL, "http://"), usbUp
}

func failoverAndBack(bridge *Bridge, usbUp *atomic.Bool) {
	ctx := context.Background()
	bridge.refreshTransport(ctx) // baseline on USB
	usbUp.Store(false)
	for i := 0; i < 3; i++ {
		bridge.refreshTransport(ctx) // the third failure switches to Wi-Fi
	}
	bridge.state.mu.Lock()
	bridge.state.lastSwitchAt = time.Now().Add(-2 * time.Minute) // past the failback dwell
	bridge.state.mu.Unlock()
	usbUp.Store(true)
	for i := 0; i < 5; i++ {
		bridge.refreshTransport(ctx) // the fifth success switches back to USB
	}
}

func TestTransportChangeEmitsDeviceEvents(t *testing.T) {
	useIsolatedAgentJobs(t)
	usbAddr, wifiAddr, usbUp := newFailoverServers(t)
	bridge := newRouteTestBridge(t, Config{DeviceIP: usbAddr, WifiIP: wifiAddr, AgentScheduler: true})
	bridge.npuSem <- struct{}{} // keep the runs waiting: this test only looks at the events
	t.Cleanup(func() { <-bridge.npuSem })
	watcher := eventAgent("aa-watch", "device_down", "device_up")
	bridge.agents.Upsert(watcher)
	t.Cleanup(func() { bridge.agents.Delete(watcher.Name) })

	failoverAndBack(bridge, usbUp)

	down := runsWithTrigger(bridge, "aa-watch", "event:device_down")
	up := runsWithTrigger(bridge, "aa-watch", "event:device_up")
	if len(down) != 1 || !strings.Contains(down[0].Detail, "Wi-Fi") {
		t.Fatalf("device_down runs = %#v, want one for the switch to Wi-Fi", down)
	}
	if len(up) != 1 || !strings.Contains(up[0].Detail, "USB") {
		t.Fatalf("device_up runs = %#v, want one for the switch back to USB", up)
	}
}

func TestDeviceEventsDoNothingWhenTheSchedulerIsOff(t *testing.T) {
	useIsolatedAgentJobs(t)
	usbAddr, wifiAddr, usbUp := newFailoverServers(t)
	bridge := newRouteTestBridge(t, Config{DeviceIP: usbAddr, WifiIP: wifiAddr})
	watcher := eventAgent("aa-watch", "device_down", "device_up")
	bridge.agents.Upsert(watcher)
	t.Cleanup(func() { bridge.agents.Delete(watcher.Name) })

	failoverAndBack(bridge, usbUp)

	if runs := bridge.agents.sched.snapshot(); len(runs) != 0 || countAgentJobs("aa-watch") != 0 {
		t.Fatalf("scheduler off: event runs = %#v", runs)
	}
	if bridge.state.activeTransport != "usb" {
		t.Fatalf("failover itself changed: active transport %q", bridge.state.activeTransport)
	}
}

func TestHealthIncidentStartsEventTriggersOncePerIncident(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, eventAgent("aa-health", "health_incident"))
	healthy := false
	component := componentDefinition{
		name:  "zz-test",
		probe: func(context.Context) (bool, string, error) { return healthy, "broken part", nil },
	}
	ctx := context.Background()

	bridge.healthRegistry.checkComponent(ctx, component) // incident opens
	bridge.healthRegistry.checkComponent(ctx, component) // same incident
	runs := runsWithTrigger(bridge, "aa-health", "event:health_incident")
	if len(runs) != 1 || runs[0].Detail != "zz-test: broken part" {
		t.Fatalf("runs after one incident = %#v, want one", runs)
	}
	waitFor(t, "first incident run ends", func() bool {
		return runsWithTrigger(bridge, "aa-health", "event:health_incident")[0].Outcome == "completed"
	})

	healthy = true
	bridge.healthRegistry.checkComponent(ctx, component) // incident closes
	healthy = false
	bridge.healthRegistry.checkComponent(ctx, component) // a new incident
	if runs := runsWithTrigger(bridge, "aa-health", "event:health_incident"); len(runs) != 2 {
		t.Fatalf("runs after two incidents = %#v, want two", runs)
	}
}

func TestTheSameEventIncidentStartsATriggerOnce(t *testing.T) {
	bridge, _ := newSchedulerTestBridge(t, Config{AgentScheduler: true}, eventAgent("aa-health", "health_incident"))

	first := bridge.emitBridgeEvent("health_incident", "zz: down", "incident-1")
	if first == nil || first.Agent != "aa-health" || first.Trigger != "event:health_incident" {
		t.Fatalf("event started %#v, want the aa-health run", first)
	}
	waitAgentJobStatus(t, first, "completed")
	if again := bridge.emitBridgeEvent("health_incident", "zz: down", "incident-1"); again != nil {
		t.Fatalf("the same incident started a second run %s", again.ID)
	}
	if runs := runsWithTrigger(bridge, "aa-health", "event:health_incident"); len(runs) != 1 {
		t.Fatalf("runs = %#v, want one", runs)
	}
}
