package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// The Tiiny side of making room: its RAM, its running NPU models and web
// apps. The device's replies are read loosely (field names vary by
// firmware); what cannot be read counts as absent.

// tiinyRAM is the Tiiny's host memory in bytes; 0 means unknown.
type tiinyRAM struct {
	Total int64 `json:"total_bytes"`
	Used  int64 `json:"used_bytes"`
	Free  int64 `json:"free_bytes"`
}

func (b *Bridge) deviceGetJSON(ctx context.Context, path string) (any, bool) {
	base := b.activeDeviceURL()
	if base == nil {
		return nil, false
	}
	code, raw, err := b.callDevice(ctx, base, http.MethodGet, path, base.Host, nil)
	var value any
	if err != nil || code >= http.StatusBadRequest || json.Unmarshal(raw, &value) != nil {
		return nil, false
	}
	return value, true
}

// tiinyMemory reads the system memory from /api/v1/sys/status.
func (b *Bridge) tiinyMemory(ctx context.Context) tiinyRAM {
	var ram tiinyRAM
	value, ok := b.deviceGetJSON(ctx, "/api/v1/sys/status")
	if ok {
		walkJSONNumbers(value, "", func(key string, n float64) { ram.note(key, int64(n)) })
	}
	if ram.Free == 0 && ram.Total > 0 && ram.Used > 0 {
		ram.Free = ram.Total - ram.Used
	}
	return ram
}

// note keeps a byte count whose key names system memory, not NPU or disk.
func (ram *tiinyRAM) note(key string, n int64) {
	key = strings.ToLower(key)
	if !strings.Contains(key, "mem") || n < 1<<20 || strings.Contains(key, "npu") || strings.Contains(key, "gpu") || strings.Contains(key, "vram") {
		return
	}
	targets := []struct {
		words  []string
		target *int64
	}{
		{[]string{"total"}, &ram.Total},
		{[]string{"used"}, &ram.Used},
		{[]string{"free", "avail"}, &ram.Free},
	}
	for _, t := range targets {
		for _, word := range t.words {
			if strings.Contains(key, word) && *t.target == 0 {
				*t.target = n
				return
			}
		}
	}
}

// walkJSONNumbers calls fn for every number with its dotted key path.
func walkJSONNumbers(value any, path string, fn func(string, float64)) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			walkJSONNumbers(child, path+"."+key, fn)
		}
	case []any:
		for _, child := range v {
			walkJSONNumbers(child, path, fn)
		}
	case float64:
		fn(path, v)
	}
}

// collectJSONStrings returns the string values of key anywhere in value,
// for objects that pass keep.
func collectJSONStrings(value any, key string, keep func(map[string]any) bool) []string {
	var out []string
	switch v := value.(type) {
	case map[string]any:
		if s, ok := v[key].(string); ok && s != "" && keep(v) {
			out = append(out, s)
		}
		for _, child := range v {
			out = append(out, collectJSONStrings(child, key, keep)...)
		}
	case []any:
		for _, child := range v {
			out = append(out, collectJSONStrings(child, key, keep)...)
		}
	}
	return out
}

func (b *Bridge) tiinyTotalRAM(ctx context.Context) int64 {
	if total := b.tiinyMemory(ctx).Total; total > 0 {
		return total
	}
	return hfDefaultUsableRAM
}

func isRunningEntry(entry map[string]any) bool {
	status, _ := entry["status"].(string)
	return status == "" || strings.EqualFold(status, "running")
}

// runningNPUModels lists the models running on the Tiiny's NPU.
func (b *Bridge) runningNPUModels(ctx context.Context) []string {
	value, ok := b.deviceGetJSON(ctx, "/api/v1/models/running")
	if !ok {
		return nil
	}
	return collectJSONStrings(value, "id", isRunningEntry)
}

// runningWebApps lists the running Tiiny web apps by container name.
func (b *Bridge) runningWebApps(ctx context.Context) []string {
	value, ok := b.deviceGetJSON(ctx, "/api/v1/webapp/running")
	if !ok {
		return nil
	}
	return collectJSONStrings(value, "app_container_name", isRunningEntry)
}

// isOpenWebUIApp is OpenWebUI or its Ollama sidecar, which serve hf.co/
// models and are never stopped to make room.
func isOpenWebUIApp(name string) bool { return strings.HasPrefix(name, "wa-openwebui") }

func (b *Bridge) devicePost(ctx context.Context, path string, body []byte) error {
	base := b.activeDeviceURL()
	if base == nil {
		return fmt.Errorf("no Tiiny address")
	}
	code, raw, err := b.callDevice(ctx, base, http.MethodPost, path, base.Host, body)
	if err == nil && code >= http.StatusBadRequest {
		err = fmt.Errorf("HTTP %d: %s", code, strings.TrimSpace(string(raw)))
	}
	return err
}

func (b *Bridge) stopNPUModels(ctx context.Context, report *hfFreedReport) {
	pinned := b.pinnedModelName()
	for _, id := range b.runningNPUModels(ctx) {
		if !isSafeDeviceModelName(id) || b.devicePost(ctx, "/api/v1/models/"+id+"/stop", nil) != nil {
			continue
		}
		item := "stopped NPU model " + id
		if id == pinned {
			item += " (the pinned model; the pin watchdog starts it again later)"
		}
		report.Items = append(report.Items, item)
	}
}

func (b *Bridge) stopOtherWebApps(ctx context.Context, report *hfFreedReport) {
	for _, name := range b.runningWebApps(ctx) {
		if isOpenWebUIApp(name) {
			continue
		}
		body, _ := json.Marshal(map[string]string{"app_container_name": name})
		if b.devicePost(ctx, "/api/v1/webapp/stop", body) == nil {
			report.Items = append(report.Items, "stopped web app "+name)
		}
	}
}

func (b *Bridge) pinnedModelName() string {
	b.state.mu.RLock()
	defer b.state.mu.RUnlock()
	return strings.TrimSpace(b.cfg.PinnedModel)
}
