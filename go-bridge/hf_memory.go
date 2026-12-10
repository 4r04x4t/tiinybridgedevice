package main

import (
	"context"
	"net/http"
)

// hfMemoryOverview is GET /router/hf/memory: the Tiiny's RAM and everything
// in it the bridge could free for an hf.co/ model, per make-room mode.
type hfMemoryOverview struct {
	TiinyRAM       tiinyRAM        `json:"tiiny_ram"`
	OllamaLoaded   []hfLoadedModel `json:"ollama_loaded"`
	OllamaError    string          `json:"ollama_error,omitempty"`
	NPURunning     []string        `json:"npu_running"`
	PinnedModel    string          `json:"pinned_model,omitempty"`
	WebAppsRunning []string        `json:"webapps_running"`
	MakeRoomMode   string          `json:"make_room_mode"`
	CouldFree      map[string]any  `json:"could_free"`
}

func (b *Bridge) hfMemory(ctx context.Context) hfMemoryOverview {
	overview := hfMemoryOverview{
		TiinyRAM:     b.tiinyMemory(ctx),
		NPURunning:   nonNil(b.runningNPUModels(ctx)),
		PinnedModel:  b.pinnedModelName(),
		MakeRoomMode: b.hfMakeRoomMode(),
	}
	loaded, err := b.ollamaLoadedModels(ctx)
	if err != nil {
		overview.OllamaError = err.Error()
	}
	overview.OllamaLoaded = loaded
	if overview.OllamaLoaded == nil {
		overview.OllamaLoaded = []hfLoadedModel{}
	}
	overview.WebAppsRunning = nonNil(b.runningWebApps(ctx))
	overview.CouldFree = couldFree(overview)
	return overview
}

func couldFree(o hfMemoryOverview) map[string]any {
	var ollamaBytes int64
	for _, model := range o.OllamaLoaded {
		ollamaBytes += model.Size
	}
	stoppable := []string{}
	for _, name := range o.WebAppsRunning {
		if !isOpenWebUIApp(name) {
			stoppable = append(stoppable, name)
		}
	}
	return map[string]any{
		"off":    map[string]any{"bytes": 0},
		"ollama": map[string]any{"bytes": ollamaBytes, "readable": formatGiB(ollamaBytes)},
		"all": map[string]any{"ollama_bytes": ollamaBytes, "readable": formatGiB(ollamaBytes) + " plus the NPU models and web apps",
			"npu_models": o.NPURunning, "webapps": stoppable},
	}
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func (b *Bridge) handleRouterHFMemory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, http.StatusOK, b.hfMemory(r.Context()))
}

// executeMCPMemory is tiiny_memory: GET /router/hf/memory.
func (b *Bridge) executeMCPMemory(ctx context.Context, _ map[string]any) map[string]any {
	return b.mcpInternalRoute(ctx, http.MethodGet, "/router/hf/memory", map[string]any{})
}
