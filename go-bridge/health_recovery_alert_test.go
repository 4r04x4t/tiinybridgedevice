package main

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// healthAlertSink captures bridge alerts synchronously through bridgeAlertSink.
type healthAlertSink struct {
	mu    sync.Mutex
	names []string
	texts []string
}

func captureHealthAlerts(bridge *Bridge) *healthAlertSink {
	sink := &healthAlertSink{}
	bridge.bridgeAlertSink = func(name, message string) {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		sink.names = append(sink.names, name)
		sink.texts = append(sink.texts, message)
	}
	return sink
}

func (s *healthAlertSink) snapshot() ([]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.names...), append([]string(nil), s.texts...)
}

func TestHealthRecoveryWithoutIncidentIsSilent(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	sink := captureHealthAlerts(bridge)
	registry := newHealthRegistry(bridge)
	component := componentDefinition{
		name:  "always_fine",
		probe: func(context.Context) (bool, string, error) { return true, "fine", nil },
	}
	registry.checkComponent(context.Background(), component)
	registry.checkComponent(context.Background(), component)
	if names, _ := sink.snapshot(); len(names) != 0 {
		t.Fatalf("a component that never failed sent alerts: %v", names)
	}
}

// After a successful repair the re-probe marks the component healthy, but the
// recovery alert waits for the next scheduled check, so it cannot overtake the
// degraded alert that is still being sent.
func TestHealthRepairDefersRecoveryToNextProbe(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	sink := captureHealthAlerts(bridge)
	registry := newHealthRegistry(bridge)
	healthy := false
	component := componentDefinition{
		name:   "repairable",
		probe:  func(context.Context) (bool, string, error) { return healthy, "detail", nil },
		repair: func(context.Context) error { healthy = true; return nil },
	}
	ctx := context.Background()

	registry.checkComponent(ctx, component)
	names, _ := sink.snapshot()
	if len(names) != 1 || names[0] != "health-repairable" {
		t.Fatalf("after the repair check alerts = %v, want only the degraded alert", names)
	}
	registry.checkComponent(ctx, component)
	registry.checkComponent(ctx, component)
	names, _ = sink.snapshot()
	if len(names) != 2 || names[1] != "health-repairable-recovered" {
		t.Fatalf("alerts after the next checks = %v, want one recovered alert", names)
	}
}

func TestHealthAlertsUseBridgeDefaultLanguage(t *testing.T) {
	t.Cleanup(func() { i18n.setDefault("") })
	cases := []struct {
		lang, degraded, recovered string
	}{
		{"hu", "Komponens hibás: x (d)", "Komponens helyreállt: x (d)"},
		{"", "Component degraded: x (d)", "Component recovered: x (d)"},
	}
	for _, tc := range cases {
		bridge := newRouteTestBridge(t, Config{Lang: tc.lang})
		sink := captureHealthAlerts(bridge)
		bridge.alertComponentIncident("x", "d")
		bridge.alertComponentRecovered("x", "d")
		_, texts := sink.snapshot()
		if len(texts) != 2 || texts[0] != tc.degraded || texts[1] != tc.recovered {
			t.Errorf("--lang %q: alert texts = %q", tc.lang, texts)
		}
	}
}

// A failing probe error still opens one incident and the next healthy probe
// closes it with exactly one recovered alert.
func TestHealthProbeErrorIncidentRecoversOnce(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	sink := captureHealthAlerts(bridge)
	registry := newHealthRegistry(bridge)
	var probeErr error = errors.New("down")
	component := componentDefinition{
		name:  "erroring",
		probe: func(context.Context) (bool, string, error) { return probeErr == nil, "", probeErr },
	}
	ctx := context.Background()
	registry.checkComponent(ctx, component)
	registry.checkComponent(ctx, component)
	probeErr = nil
	registry.checkComponent(ctx, component)
	registry.checkComponent(ctx, component)
	names, _ := sink.snapshot()
	want := []string{"health-erroring", "health-erroring-recovered"}
	if len(names) != len(want) || names[0] != want[0] || names[1] != want[1] {
		t.Fatalf("alerts = %v, want %v", names, want)
	}
}
