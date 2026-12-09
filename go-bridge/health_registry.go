package main

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const componentRepairLimit = 3

type componentHealth struct {
	Name          string `json:"name"`
	Healthy       bool   `json:"healthy"`
	Detail        string `json:"detail,omitempty"`
	LastChecked   string `json:"last_checked,omitempty"`
	LastRepair    string `json:"last_repair,omitempty"`
	LastResult    string `json:"last_result,omitempty"`
	RepairsInHour int    `json:"repairs_in_hour"`
	repairTimes   []time.Time
	incidentOpen  bool
}

type componentDefinition struct {
	name   string
	probe  func(context.Context) (bool, string, error)
	repair func(context.Context) error
}

type HealthRegistry struct {
	bridge *Bridge
	mu     sync.Mutex
	states map[string]*componentHealth
}

func newHealthRegistry(bridge *Bridge) *HealthRegistry {
	return &HealthRegistry{
		bridge: bridge,
		states: make(map[string]*componentHealth),
	}
}

func (h *HealthRegistry) definitions() []componentDefinition {
	return []componentDefinition{
		{
			name: "tiiny_link",
			probe: func(ctx context.Context) (bool, string, error) {
				h.bridge.refreshTransport(ctx)
				h.bridge.state.mu.RLock()
				ok := h.bridge.state.usbReachable || h.bridge.state.wifiReachable
				transport := h.bridge.state.activeTransport
				h.bridge.state.mu.RUnlock()
				return ok, "transport=" + transport, nil
			},
			repair: func(ctx context.Context) error {
				h.bridge.refreshTransport(ctx)
				return nil
			},
		},
		{
			name: "tiiny_auth",
			probe: func(context.Context) (bool, string, error) {
				return h.bridge.auth.Get() != "", map[bool]string{true: "token loaded", false: "token missing"}[h.bridge.auth.Get() != ""], nil
			},
			repair: func(ctx context.Context) error {
				refreshed, err := h.bridge.refreshTiinyAuth(ctx, h.bridge.auth.Get())
				if err != nil {
					return err
				}
				if !refreshed && h.bridge.auth.Get() == "" {
					return fmt.Errorf("TIINY_PASSWORD is not configured or refresh is cooling down")
				}
				return nil
			},
		},
		{
			name: "pinned_model",
			probe: func(ctx context.Context) (bool, string, error) {
				model := strings.TrimSpace(h.bridge.cfg.PinnedModel)
				if model == "" {
					return true, "not configured", nil
				}
				base := h.bridge.activeDeviceURL()
				if base == nil {
					return false, "device unavailable", nil
				}
				status, raw, err := h.bridge.callDevice(ctx, base, http.MethodGet, "/api/v1/models/running", base.Host, nil)
				ok := err == nil && status < http.StatusBadRequest && isModelRunning(raw, model)
				return ok, model, err
			},
			repair: func(ctx context.Context) error {
				if strings.TrimSpace(h.bridge.cfg.PinnedModel) == "" {
					return nil
				}
				h.bridge.checkAndPinModel(ctx)
				return nil
			},
		},
		{
			name: "openwebui",
			probe: func(ctx context.Context) (bool, string, error) {
				base := h.bridge.activeDeviceURL()
				if base == nil {
					return true, "device unavailable", nil
				}
				owuiBase := h.bridge.openWebUIBase(base)
				ok := h.bridge.probeOpenWebUI(ctx, owuiBase)
				return ok, owuiBase.Host, nil
			},
			repair: func(ctx context.Context) error {
				return h.bridge.ensureOpenWebUIRunning(ctx)
			},
		},
		{
			name: "clock",
			probe: func(context.Context) (bool, string, error) {
				return isClockSane(), time.Now().UTC().Format(time.RFC3339), nil
			},
			repair: func(ctx context.Context) error {
				h.bridge.syncClockFromDevice(ctx)
				return nil
			},
		},
		{
			name: "dyndns",
			probe: func(context.Context) (bool, string, error) {
				status := getDynDNSStatus()
				if h.bridge.cfg.DynDNSProvider == "" {
					return true, "not configured", nil
				}
				ok := strings.EqualFold(status.LastResult, "ok") || strings.HasPrefix(status.LastResult, "OK")
				return ok, status.LastResult, nil
			},
			repair: func(ctx context.Context) error {
				h.bridge.updateDynDNSOnce(ctx)
				return nil
			},
		},
		{
			name: "memory",
			probe: func(context.Context) (bool, string, error) {
				freeKB := readFreeRAMKB()
				return freeKB == 0 || freeKB > 2048, fmt.Sprintf("free_kb=%d", freeKB), nil
			},
			repair: func(context.Context) error {
				debug.FreeOSMemory()
				return nil
			},
		},
		{
			name: "tmpfs",
			probe: func(context.Context) (bool, string, error) {
				var stat syscall.Statfs_t
				if err := syscall.Statfs("/tmp", &stat); err != nil {
					return false, "", err
				}
				freeBytes := stat.Bavail * uint64(stat.Bsize)
				return freeBytes > 1024*1024, fmt.Sprintf("free_bytes=%d", freeBytes), nil
			},
		},
		{
			name: "telegram",
			probe: func(context.Context) (bool, string, error) {
				if h.bridge.cfg.TGToken == "" {
					return true, "not configured", nil
				}
				return true, "configured (" + h.bridge.cfg.TGMode + ")", nil
			},
		},
	}
}

func (h *HealthRegistry) RunOnce(ctx context.Context) {
	for _, component := range h.definitions() {
		h.checkComponent(ctx, component)
	}
}

func (h *HealthRegistry) start(ctx context.Context) {
	h.RunOnce(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.RunOnce(ctx)
		}
	}
}

func (h *HealthRegistry) checkComponent(ctx context.Context, component componentDefinition) {
	now := time.Now()
	ok, detail, err := component.probe(ctx)
	state := h.state(component.name)
	h.mu.Lock()
	wasOpen := state.incidentOpen
	state.Healthy = ok && err == nil
	state.Detail = detail
	state.LastChecked = now.UTC().Format(time.RFC3339)
	if err != nil {
		state.LastResult = err.Error()
	} else {
		state.LastResult = "ok"
	}
	h.pruneRepairs(state, now)
	h.mu.Unlock()

	if state.Healthy {
		h.mu.Lock()
		state.incidentOpen = false
		h.mu.Unlock()
		return
	}
	h.mu.Lock()
	state.incidentOpen = true
	h.mu.Unlock()
	if !wasOpen {
		h.bridge.alertComponentIncident(component.name, state.Detail)
	}
	if component.repair == nil || !h.takeRepairBudget(component.name, now) {
		return
	}
	repairErr := component.repair(ctx)
	h.mu.Lock()
	state.LastRepair = now.UTC().Format(time.RFC3339)
	if repairErr != nil {
		state.LastResult = repairErr.Error()
		recordAudit(nil, "component_repair", "failed", component.name+": "+repairErr.Error())
	} else {
		state.LastResult = "repaired"
		recordAudit(nil, "component_repair", "ok", component.name)
	}
	h.mu.Unlock()
	healthy, _, probeErr := component.probe(ctx)
	h.mu.Lock()
	state.Healthy = healthy && probeErr == nil
	h.mu.Unlock()
}

func (h *HealthRegistry) state(name string) *componentHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	state, ok := h.states[name]
	if !ok {
		state = &componentHealth{Name: name}
		h.states[name] = state
	}
	return state
}

func (h *HealthRegistry) takeRepairBudget(name string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.states[name]
	h.pruneRepairs(state, now)
	if len(state.repairTimes) >= componentRepairLimit {
		return false
	}
	state.repairTimes = append(state.repairTimes, now)
	return true
}

func (h *HealthRegistry) pruneRepairs(state *componentHealth, now time.Time) {
	filtered := state.repairTimes[:0]
	for _, repaired := range state.repairTimes {
		if now.Sub(repaired) < time.Hour {
			filtered = append(filtered, repaired)
		}
	}
	state.repairTimes = filtered
	state.RepairsInHour = len(filtered)
}

func (h *HealthRegistry) Snapshot() []componentHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make([]componentHealth, 0, len(h.states))
	for _, state := range h.states {
		copy := *state
		copy.repairTimes = nil
		result = append(result, copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func (b *Bridge) componentHealthSnapshot() []componentHealth {
	if b.healthRegistry == nil {
		return nil
	}
	return b.healthRegistry.Snapshot()
}

func (b *Bridge) alertComponentIncident(name, detail string) {
	if b.cfg.TGToken == "" {
		return
	}
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	b.goSafe("health-alert-"+name, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for chatID := range allowed {
			b.tgSendMessage(ctx, b.httpClient, chatID, fmt.Sprintf("Component degraded: %s (%s)", name, detail))
		}
	})
}
