package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHealthRegistryEnforcesRepairBudget(t *testing.T) {
	bridge := &Bridge{}
	registry := newHealthRegistry(bridge)
	bridge.healthRegistry = registry
	var probes, repairs atomic.Int32
	definition := componentDefinition{
		name: "test-component",
		probe: func(context.Context) (bool, string, error) {
			probes.Add(1)
			return false, "degraded", nil
		},
		repair: func(context.Context) error {
			repairs.Add(1)
			return fmt.Errorf("still degraded")
		},
	}
	for index := 0; index < componentRepairLimit+2; index++ {
		registry.checkComponent(context.Background(), definition)
	}
	if repairs.Load() != componentRepairLimit {
		t.Fatalf("repairs = %d", repairs.Load())
	}
	if probes.Load() != int32(componentRepairLimit*2+2) {
		t.Fatalf("probes = %d", probes.Load())
	}
	state := registry.state("test-component")
	if state.Healthy || state.RepairsInHour != componentRepairLimit {
		t.Fatalf("state = %#v", state)
	}
}

func TestHealthRegistrySnapshotsAreStableAndSorted(t *testing.T) {
	bridge := &Bridge{}
	registry := newHealthRegistry(bridge)
	registry.states["z"] = &componentHealth{Name: "z", Healthy: true}
	registry.states["a"] = &componentHealth{Name: "a", Healthy: false}
	snapshot := registry.Snapshot()
	if len(snapshot) != 2 || snapshot[0].Name != "a" || snapshot[1].Name != "z" {
		t.Fatalf("snapshot = %#v", snapshot)
	}
}

func TestHealthIncludesComponentSnapshot(t *testing.T) {
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	bridge.healthRegistry.states["sample"] = &componentHealth{Name: "sample", Healthy: true}
	recorder := httptest.NewRecorder()
	bridge.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"components"`) {
		t.Fatalf("health = %d %s", recorder.Code, recorder.Body.String())
	}
}
