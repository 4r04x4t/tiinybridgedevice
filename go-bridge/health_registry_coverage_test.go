package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHealthRegistryChecksDefinitionsAndSnapshots(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	registry := newHealthRegistry(bridge)
	bridge.healthRegistry = registry

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	registry.RunOnce(ctx)
	if len(registry.definitions()) == 0 {
		t.Fatal("health registry has no definitions")
	}
	states := registry.Snapshot()
	if len(states) != len(registry.definitions()) {
		t.Fatalf("health states = %d, definitions = %d", len(states), len(registry.definitions()))
	}
	if snapshot := bridge.componentHealthSnapshot(); len(snapshot) != len(states) {
		t.Fatalf("bridge snapshot = %d", len(snapshot))
	}
	unknown := newClientBridgeForRegistry(t)
	if snapshot := unknown.componentHealthSnapshot(); snapshot != nil {
		t.Fatalf("unconfigured health snapshot = %#v", snapshot)
	}

	stopped, stop := context.WithCancel(context.Background())
	stop()
	registry.start(stopped)
}

func TestHealthRegistryRepairBudgetAndFailureTransitions(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	registry := newHealthRegistry(bridge)
	now := time.Now()
	attempts := 0
	component := componentDefinition{
		name: "test_component",
		probe: func(context.Context) (bool, string, error) {
			return false, "not healthy", nil
		},
		repair: func(context.Context) error {
			attempts++
			return errors.New("repair failed")
		},
	}
	for i := 0; i < componentRepairLimit+2; i++ {
		registry.checkComponent(context.Background(), component)
	}
	if attempts != componentRepairLimit {
		t.Fatalf("repair attempts = %d", attempts)
	}
	state := registry.state(component.name)
	registry.mu.Lock()
	state.repairTimes = append(state.repairTimes, now.Add(-2*time.Hour))
	registry.pruneRepairs(state, now)
	registry.mu.Unlock()
	if state.Healthy {
		t.Fatal("failed component marked healthy")
	}
	if !state.incidentOpen || state.LastResult == "" || state.LastRepair == "" {
		t.Fatalf("component state = %#v", state)
	}

	healthy := componentDefinition{
		name: "healthy_component",
		probe: func(context.Context) (bool, string, error) {
			return true, "healthy", nil
		},
	}
	registry.checkComponent(context.Background(), healthy)
	if state := registry.state(healthy.name); state.incidentOpen || !state.Healthy {
		t.Fatalf("healthy component state = %#v", state)
	}
}

func newClientBridgeForRegistry(t *testing.T) *Bridge {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	bridge.healthRegistry = nil
	return bridge
}
