package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
)

type mcpToolKind uint8
type mcpToolHandler func(context.Context, map[string]any) map[string]any

const (
	mcpToolRouteSet mcpToolKind = iota
	mcpToolHealth
	mcpToolStats
	mcpToolListModels
	mcpToolModelControl
	mcpToolChat
	mcpToolNPUStatus
	mcpToolVaultQuery
	mcpToolSysStatus
	mcpToolWebAppControl
	mcpToolGenerateImage
	mcpToolTTS
	mcpToolModelTest
	mcpToolJobStatus
	mcpToolAgentRun
	mcpToolLocalAgentTask
	mcpToolHFPull
	mcpToolHFDelete
	mcpToolHFPS
	mcpToolHFLoad
	mcpToolHFUnload
	mcpToolMemory
)

var mcpToolKinds = map[string]mcpToolKind{
	"route_set":            mcpToolRouteSet,
	"tiiny_health":         mcpToolHealth,
	"tiiny_stats":          mcpToolStats,
	"tiiny_list_models":    mcpToolListModels,
	"tiiny_model_control":  mcpToolModelControl,
	"tiiny_chat":           mcpToolChat,
	"tiiny_npu_status":     mcpToolNPUStatus,
	"tiiny_vault_query":    mcpToolVaultQuery,
	"tiiny_sys_status":     mcpToolSysStatus,
	"tiiny_webapp_control": mcpToolWebAppControl,
	"tiiny_generate_image": mcpToolGenerateImage,
	"tiiny_tts":            mcpToolTTS,
	"tiiny_model_test":     mcpToolModelTest,
	"job_status":           mcpToolJobStatus,
	"job_result":           mcpToolJobStatus,
	"agent_run":            mcpToolAgentRun,
	"local_agent_task":     mcpToolLocalAgentTask,
	"tiiny_hf_pull":        mcpToolHFPull,
	"tiiny_hf_delete":      mcpToolHFDelete,
	"tiiny_hf_ps":          mcpToolHFPS,
	"tiiny_hf_load":        mcpToolHFLoad,
	"tiiny_hf_unload":      mcpToolHFUnload,
	"tiiny_memory":         mcpToolMemory,
}

func (b *Bridge) executeMCPRouteSet(_ context.Context, args map[string]any) map[string]any {
	client, _ := args["client"].(string)
	mode, _ := args["mode"].(string)
	duration := ""
	if value, ok := args["for"]; ok {
		parsed, valid := value.(string)
		if !valid {
			return mcpTextResult("Invalid route duration: expected string", true)
		}
		duration = parsed
	}
	route, err := b.routes.Set(client, mode, duration)
	if err != nil {
		return mcpTextResult(err.Error(), true)
	}
	out, _ := json.Marshal(route)
	return mcpTextResult(string(out), false)
}

// executeMCPHealth reports the state the monitor loop last recorded, like
// /health. On the bridge it must not probe: the tool is open to client tokens,
// and a probe on demand would let any of them trigger device requests, the
// LAN discovery broadcast and changes to the failover counters. Only the
// user's own stdio process probes, because no monitor loop runs there.
func (b *Bridge) executeMCPHealth(ctx context.Context, _ map[string]any) map[string]any {
	if stdio, _ := ctx.Value(localStdioCallerKey{}).(bool); stdio {
		b.refreshTransport(ctx)
	}
	b.state.mu.RLock()
	payload := map[string]any{
		"status":           "ok",
		"active_transport": b.state.activeTransport,
		"usb_reachable":    b.state.usbReachable,
		"wifi_reachable":   b.state.wifiReachable,
		"tailscale_ip":     detectTailscaleIP(),
		"watchdog":         b.state.watchdog,
	}
	b.state.mu.RUnlock()
	out, _ := json.MarshalIndent(payload, "", "  ")
	return mcpTextResult(string(out), false)
}

func (b *Bridge) executeMCPStats(_ context.Context, _ map[string]any) map[string]any {
	out, _ := json.MarshalIndent(b.tokens.Snapshot(), "", "  ")
	return mcpTextResult(string(out), false)
}

// executeMCPListModels lists the models as GET /v1/models does: the Tiiny
// runtime's models and the hf.co/ models pulled into its OpenWebUI Ollama.
func (b *Bridge) executeMCPListModels(ctx context.Context, _ map[string]any) map[string]any {
	return b.unifiedModelsResult(ctx)
}

func (b *Bridge) executeMCPModelControl(ctx context.Context, args map[string]any) map[string]any {
	action, _ := args["action"].(string)
	modelID, _ := args["model_id"].(string)
	path, label, err := mcpModelControlPath(action, strings.TrimSpace(modelID))
	if err != nil {
		return mcpTextResult(err.Error(), true)
	}
	base := b.activeDeviceURL()
	if base == nil {
		return mcpTextResult("No Tiiny device URL configured", true)
	}
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, path, base.Host, []byte("{}"))
	if err != nil {
		return mcpTextResult(label+" failed: "+err.Error(), true)
	}
	// The device answers a refused or failed action with an HTTP error; that
	// must reach the caller as a tool error, not as a successful result.
	return mcpTextResult(fmt.Sprintf("%s -> HTTP %d\n%s", label, code, strings.TrimSpace(string(raw))), code >= 400)
}

func mcpModelControlPath(action, modelID string) (path, label string, err error) {
	switch action {
	case "interrupt_all":
		return "/api/v1/models/interrupt_all", "interrupt_all", nil
	case "start", "stop":
		if modelID == "" {
			return "", "", fmt.Errorf("Missing required argument: model_id")
		}
		if !isSafeDeviceModelName(modelID) {
			return "", "", fmt.Errorf("Invalid model_id")
		}
		return fmt.Sprintf("/api/v1/models/%s/%s", modelID, action), action + " " + modelID, nil
	default:
		return "", "", fmt.Errorf("Unsupported action: %s", action)
	}
}

func (b *Bridge) executeMCPNPUStatus(ctx context.Context, _ map[string]any) map[string]any {
	base := b.activeDeviceURL()
	if base == nil {
		return mcpTextResult("No Tiiny device URL configured", true)
	}
	code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/npu/status", base.Host, nil)
	if err != nil || code >= 400 {
		return mcpTextResult(fmt.Sprintf("NPU status failed (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw))), true)
	}
	return mcpTextResult(string(raw), false)
}

func (b *Bridge) executeMCPVaultQuery(ctx context.Context, args map[string]any) map[string]any {
	question, _ := args["question"].(string)
	question = strings.TrimSpace(question)
	if question == "" {
		return mcpTextResult("Missing required argument: question", true)
	}
	base := b.activeDeviceURL()
	if base == nil {
		return mcpTextResult("No Tiiny device URL configured", true)
	}
	// The question is a query string, not part of the path: inside the path the
	// "?" is percent-encoded and the device never sees a question.
	query := url.Values{"question": {question}}.Encode()
	code, raw, err := b.callDeviceQuery(ctx, base, http.MethodGet, "/kb/query", query, "kb.tiiny.local", nil)
	if err != nil || code >= 400 {
		return mcpTextResult(fmt.Sprintf("Vault query failed (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw))), true)
	}
	return mcpTextResult(string(raw), false)
}

func (b *Bridge) executeMCPSysStatus(ctx context.Context, _ map[string]any) map[string]any {
	base := b.activeDeviceURL()
	if base == nil {
		return mcpTextResult("No Tiiny device URL configured", true)
	}
	code, statusRaw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/sys/status", base.Host, nil)
	if err != nil || code >= 400 {
		return mcpTextResult(fmt.Sprintf("System status failed (http=%d err=%v): %s", code, err, strings.TrimSpace(string(statusRaw))), true)
	}
	// The power mode is an extra: a device without that endpoint still has a status.
	_, powerRaw, _ := b.callDevice(ctx, base, http.MethodGet, "/api/v1/sys/ac_power/", base.Host, nil)
	return mcpTextResult(fmt.Sprintf("sys_status=%s\nac_power=%s", strings.TrimSpace(string(statusRaw)), strings.TrimSpace(string(powerRaw))), false)
}

func (b *Bridge) executeMCPWebAppControl(ctx context.Context, args map[string]any) map[string]any {
	base := b.activeDeviceURL()
	if base == nil {
		return mcpTextResult("No Tiiny device URL configured", true)
	}
	action, _ := args["action"].(string)
	switch action {
	case "list", "running":
		path := "/api/v1/webapp/"
		if action == "running" {
			path += "running"
		}
		_, raw, err := b.callDevice(ctx, base, http.MethodGet, path, base.Host, nil)
		if err != nil {
			return mcpTextResult(err.Error(), true)
		}
		return mcpTextResult(string(raw), false)
	case "start", "stop":
		name, _ := args["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			return mcpTextResult("Missing required argument: name", true)
		}
		body, _ := json.Marshal(map[string]string{"app_container_name": name})
		code, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/webapp/"+action, base.Host, body)
		if err != nil || code >= 400 {
			return mcpTextResult(fmt.Sprintf("HTTP %d err=%v: %s", code, err, string(raw)), true)
		}
		return mcpTextResult(string(raw), false)
	default:
		return mcpTextResult("Unknown action: "+action, true)
	}
}

func (b *Bridge) executeMCPGenerateImage(ctx context.Context, args map[string]any) map[string]any {
	prompt, _ := args["prompt"].(string)
	model, _ := args["model"].(string)
	size, _ := args["size"].(string)
	if strings.TrimSpace(prompt) == "" {
		return mcpTextResult("Missing required argument: prompt", true)
	}
	if strings.TrimSpace(model) == "" {
		model = b.pickImageGenerationModel(ctx)
	}
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("No image generation model installed on Tiiny (pass model explicitly)", true)
	}
	if strings.TrimSpace(size) == "" {
		size = "512x512"
	}
	b.ensureModelRunning(ctx, model)
	body, _ := json.Marshal(map[string]any{"model": model, "prompt": prompt, "n": 1, "size": size})
	code, imageBytes, detail, err := b.tgDeviceReplySize(ctx, "/v1/images/generations", b.openaiURL.Host, body, tgMaxImageReplyBytes)
	if err != nil || code >= 400 {
		return mcpTextResult(fmt.Sprintf("Image generation failed (http=%d err=%v): %s", code, err, detail), true)
	}
	return mcpTextResult(fmt.Sprintf("Generated image (%d bytes) with model %s", imageBytes, model), false)
}

func (b *Bridge) executeMCPTTS(ctx context.Context, args map[string]any) map[string]any {
	input, _ := args["input"].(string)
	model, _ := args["model"].(string)
	voice, _ := args["voice"].(string)
	if strings.TrimSpace(input) == "" {
		return mcpTextResult("Missing required argument: input", true)
	}
	if strings.TrimSpace(model) == "" {
		model = b.pickInstalledModelByType(ctx, "text-to-speech", "tts")
	}
	if strings.TrimSpace(model) == "" {
		return mcpTextResult("No TTS model installed on Tiiny (pass model explicitly)", true)
	}
	b.ensureModelRunning(ctx, model)
	payload := map[string]any{"model": model, "input": input}
	if strings.TrimSpace(voice) != "" && !strings.Contains(strings.ToLower(model), "base") {
		payload["voice"] = voice
	}
	body, _ := json.Marshal(payload)
	code, audioBytes, detail, err := b.tgDeviceReplySize(ctx, "/v1/audio/speech", b.openaiURL.Host, body, tgMaxSpeechBytes)
	if err != nil || code >= 400 {
		return mcpTextResult(fmt.Sprintf("TTS failed (http=%d err=%v): %s", code, err, detail), true)
	}
	return mcpTextResult(fmt.Sprintf("Synthesized %d audio bytes with model %s", audioBytes, model), false)
}

func (b *Bridge) executeMCPModelTest(ctx context.Context, args map[string]any) map[string]any {
	suite, _ := args["suite"].(string)
	if suite == "" {
		suite = "smoke"
	}
	rawModels, _ := args["models"].([]any)
	models := make([]string, 0, len(rawModels))
	for _, model := range rawModels {
		if value, ok := model.(string); ok && strings.TrimSpace(value) != "" {
			models = append(models, strings.TrimSpace(value))
		}
	}
	if len(models) == 0 {
		return mcpTextResult("Missing required argument: models", true)
	}
	body, _ := json.Marshal(map[string]any{"suite": suite, "models": models})
	req := newInternalRequest(http.MethodPost, "/router/modeltest", bytes.NewReader(body))
	carryLocalEgress(ctx, req)
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	return mcpTextResult(rec.Body.String(), rec.Code >= 400)
}

func (b *Bridge) executeMCPJobStatus(ctx context.Context, args map[string]any) map[string]any {
	id, _ := args["job_id"].(string)
	job, ok := loadAgentJobCheckpoint(id)
	// A job the caller may not read is reported exactly like a missing one,
	// so the answer does not confirm that the id exists.
	if !ok || !agentJobVisibleTo(ctx, job) {
		return mcpTextResult("job not found: "+id, true)
	}
	var out bytes.Buffer
	_ = json.Indent(&out, job.snapshotJSON(), "", "  ")
	return mcpTextResult(out.String(), false)
}

func (b *Bridge) executeMCPAgentRun(ctx context.Context, args map[string]any) map[string]any {
	agentName, _ := args["agent"].(string)
	if strings.TrimSpace(agentName) == "" {
		agentName = "web"
	}
	task, _ := args["task"].(string)
	if strings.TrimSpace(task) == "" {
		return mcpTextResult("Missing required argument: task", true)
	}
	model, _ := args["model"].(string)
	trace, _ := b.runAgentLoop(ctx, agentName, task, model, "", nil)
	out, _ := json.MarshalIndent(trace, "", "  ")
	return mcpTextResult(string(out), trace.Status == "failed")
}

func (b *Bridge) executeMCPLocalAgentTask(_ context.Context, _ map[string]any) map[string]any {
	return mcpTextResult("local_agent_task requires `tiiny-bridge --mcp-stdio --mcp-url ...` so PC read-only tools run under the project root", true)
}
