package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"
)

type mcpRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   any    `json:"error,omitempty"`
}

func mcpToolList() []map[string]any {
	// Note: append local_* token-saving tools below
	tools := []map[string]any{
		{
			"name":        "route_set",
			"description": "Set the local, cloud, or auto inference route for one named client.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"client": map[string]any{"type": "string"},
					"mode":   map[string]any{"type": "string", "enum": []string{"local", "cloud", "auto"}},
					"for":    map[string]any{"type": "string", "description": "Optional Go duration such as 15m or 2h"},
				},
				"required": []string{"client", "mode"},
			},
		},
		{
			"name":        "tiiny_health",
			"description": "Check Tiiny bridge health, active USB/Wi-Fi transport, Tailscale IP, and Model Watchdog status.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_stats",
			"description": "Get cumulative token usage (prompt, completion, total tokens) and trimmed request counts.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_list_models",
			"description": "List available models on the connected Tiiny device.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_model_control",
			"description": "Start, stop, or interrupt models on the Tiiny NPU.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "enum": []string{"start", "stop", "interrupt_all"}},
					"model_id": map[string]any{"type": "string", "description": "Model ID (required for start/stop)"},
				},
				"required": []string{"action"},
			},
		},
		{
			"name":        "tiiny_chat",
			"description": "Send a coding or reasoning prompt to the local Tiiny model via /v1/chat/completions.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt":     map[string]any{"type": "string", "description": "User prompt"},
					"model":      map[string]any{"type": "string", "description": "Optional model ID (auto-detected if omitted)"},
					"system":     map[string]any{"type": "string", "description": "Optional system instruction"},
					"max_tokens": map[string]any{"type": "integer", "description": "Optional max output tokens"},
				},
				"required": []string{"prompt"},
			},
		},
		{
			"name":        "tiiny_npu_status",
			"description": "Check live Tiiny NPU, CPU, memory usage, and running models.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_vault_query",
			"description": "Search uploaded documents and memories in Tiiny Vault (/manage/vault/kb/query).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"question": map[string]any{"type": "string", "description": "Search question for Tiiny Vault"},
				},
				"required": []string{"question"},
			},
		},
		{
			"name":        "tiiny_sys_status",
			"description": "Get Tiiny OS system status (CPU, GPU, NPU utilization, memory, and AC power mode).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_webapp_control",
			"description": "List, start, or stop Tiiny WebApps (/api/v1/webapp/).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"list", "running", "start", "stop"}},
					"name":   map[string]any{"type": "string", "description": "WebApp name (required for start/stop)"},
				},
				"required": []string{"action"},
			},
		},
		{
			"name":        "tiiny_generate_image",
			"description": "Generate an image via Tiiny (/v1/images/generations) with auto-load.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt": map[string]any{"type": "string"},
					"model":  map[string]any{"type": "string", "description": "Optional image model ID (auto-detected from Tiiny if omitted)"},
					"size":   map[string]any{"type": "string", "description": "Optional size e.g. 512x512 or 1024x1024"},
				},
				"required": []string{"prompt"},
			},
		},
		{
			"name":        "tiiny_tts",
			"description": "Synthesize speech audio via Tiiny (/v1/audio/speech) and return byte count / metadata.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"input": map[string]any{"type": "string"},
					"model": map[string]any{"type": "string"},
					"voice": map[string]any{"type": "string"},
				},
				"required": []string{"input"},
			},
		},
		{
			"name":        "tiiny_model_test",
			"description": "Run sequential model benchmark suite (smoke|multilingual|coding|coding-agent|reasoning) across one or more models.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"suite":  map[string]any{"type": "string"},
					"models": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"models"},
			},
		},
		{
			"name":        "agent_run",
			"description": "Run a named bridge agent (default: web) with a task and return the trace result.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"agent": map[string]any{"type": "string"},
					"task":  map[string]any{"type": "string"},
					"model": map[string]any{"type": "string"},
				},
				"required": []string{"task"},
			},
		},
		{
			"name":        "job_status",
			"description": "Get durable agent job status by job_id.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"job_id": map[string]any{"type": "string"}},
				"required":   []string{"job_id"},
			},
		},
		{
			"name":        "job_result",
			"description": "Get durable agent job final result by job_id.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"job_id": map[string]any{"type": "string"}},
				"required":   []string{"job_id"},
			},
		},
	}
	tools = append(tools, mcpLocalTokenToolDefs()...)
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		tool["annotations"] = map[string]any{
			"readOnlyHint":    !mcpToolSideEffect(name, nil),
			"destructiveHint": name == "route_set" || name == "tiiny_model_control" || name == "tiiny_webapp_control",
		}
	}
	return tools
}

var staticMCPSideEffectTools = map[string]bool{
	"route_set":            true,
	"tiiny_model_control":  true,
	"tiiny_chat":           true,
	"tiiny_generate_image": true,
	"tiiny_tts":            true,
	"tiiny_model_test":     true,
	"agent_run":            true,
	"local_agent_task":     true,
}

func mcpToolSideEffect(name string, args map[string]any) bool {
	if staticMCPSideEffectTools[name] {
		return true
	}
	if name != "tiiny_webapp_control" {
		return false
	}
	action, _ := args["action"].(string)
	return action != "list" && action != "running"
}

func (b *Bridge) mcpAdminAuthorized(r *http.Request) bool {
	if b.cfg.BridgeToken == "" {
		return false
	}
	token := extractClientBearerOrKey(r)
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(b.cfg.BridgeToken)) == 1
}

func mcpPermissionDenied(name string) map[string]any {
	return mcpTextResult("permission_error: admin bridge token is required for side-effecting MCP tool "+name, true)
}

func mcpTextResult(text string, isErr bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isErr,
	}
}

func (b *Bridge) dispatchMCP(ctx context.Context, req mcpRequest) *mcpResponse {
	switch req.Method {
	case "initialize":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
				"serverInfo":      map[string]any{"name": "tiiny-bridge", "version": "0.2.0"},
			},
		}
	case "notifications/initialized":
		return nil
	case "ping":
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "resources/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": b.mcpAgentResources()},
		}
	case "prompts/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"prompts": b.mcpAgentPrompts()},
		}
	case "tools/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpToolList()},
		}
	case "tools/call":
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  b.executeMCPTool(ctx, name, args),
		}
	default:
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   map[string]any{"code": -32601, "message": "Method not found: " + req.Method},
		}
	}
}

func (b *Bridge) executeMCPTool(ctx context.Context, name string, args map[string]any) map[string]any {
	switch name {
	case "route_set":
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

	case "tiiny_health":
		b.refreshTransport(ctx)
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

	case "tiiny_stats":
		out, _ := json.MarshalIndent(b.tokens.Snapshot(), "", "  ")
		return mcpTextResult(string(out), false)

	case "tiiny_list_models":
		code, raw, err := b.tgCallTiiny(ctx, http.MethodGet, "/v1/models", b.openaiURL.Host, nil)
		if err != nil {
			return mcpTextResult("Error: "+err.Error(), true)
		}
		if code >= 400 {
			return mcpTextResult(fmt.Sprintf("HTTP %d: %s", code, string(raw)), true)
		}
		if norm, nErr := normalizeModelsBytes(raw); nErr == nil {
			raw = norm
		}
		return mcpTextResult(string(raw), false)

	case "tiiny_model_control":
		action, _ := args["action"].(string)
		modelID, _ := args["model_id"].(string)
		if action == "interrupt_all" {
			return mcpTextResult(b.tgInterruptAll(ctx), false)
		}
		if action == "start" || action == "stop" {
			return mcpTextResult(b.tgControlModel(ctx, modelID, action), false)
		}
		return mcpTextResult("Unsupported action: "+action, true)

	case "tiiny_chat":
		return b.executeMCPChat(ctx, args)

	case "tiiny_npu_status":
		base := b.activeDeviceURL()
		if base == nil {
			return mcpTextResult("No Tiiny device URL configured", true)
		}
		code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/npu/status", base.Host, nil)
		if err != nil || code >= 400 {
			return mcpTextResult(fmt.Sprintf("NPU status failed (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw))), true)
		}
		return mcpTextResult(string(raw), false)

	case "tiiny_vault_query":
		q, _ := args["question"].(string)
		if strings.TrimSpace(q) == "" {
			return mcpTextResult("Missing required argument: question", true)
		}
		base := b.activeDeviceURL()
		if base == nil {
			return mcpTextResult("No Tiiny device URL configured", true)
		}
		code, raw, err := b.callDevice(ctx, base, http.MethodGet, "/kb/query?question="+url.QueryEscape(strings.TrimSpace(q)), "kb.tiiny.local", nil)
		if err != nil || code >= 400 {
			return mcpTextResult(fmt.Sprintf("Vault query failed (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw))), true)
		}
		return mcpTextResult(string(raw), false)

	case "tiiny_sys_status":
		base := b.activeDeviceURL()
		if base == nil {
			return mcpTextResult("No Tiiny device URL configured", true)
		}
		_, stRaw, _ := b.callDevice(ctx, base, http.MethodGet, "/api/v1/sys/status", base.Host, nil)
		_, acRaw, _ := b.callDevice(ctx, base, http.MethodGet, "/api/v1/sys/ac_power/", base.Host, nil)
		return mcpTextResult(fmt.Sprintf("sys_status=%s\nac_power=%s", strings.TrimSpace(string(stRaw)), strings.TrimSpace(string(acRaw))), false)

	case "tiiny_webapp_control":
		base := b.activeDeviceURL()
		if base == nil {
			return mcpTextResult("No Tiiny device URL configured", true)
		}
		act, _ := args["action"].(string)
		wname, _ := args["name"].(string)
		switch act {
		case "list":
			_, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/webapp/", base.Host, nil)
			if err != nil {
				return mcpTextResult(err.Error(), true)
			}
			return mcpTextResult(string(raw), false)
		case "running":
			_, raw, err := b.callDevice(ctx, base, http.MethodGet, "/api/v1/webapp/running", base.Host, nil)
			if err != nil {
				return mcpTextResult(err.Error(), true)
			}
			return mcpTextResult(string(raw), false)
		case "start", "stop":
			if strings.TrimSpace(wname) == "" {
				return mcpTextResult("Missing required argument: name", true)
			}
			body, _ := json.Marshal(map[string]string{"name": strings.TrimSpace(wname)})
			code, raw, err := b.callDevice(ctx, base, http.MethodPost, "/api/v1/webapp/"+act, base.Host, body)
			if err != nil || code >= 400 {
				return mcpTextResult(fmt.Sprintf("HTTP %d err=%v: %s", code, err, string(raw)), true)
			}
			return mcpTextResult(string(raw), false)
		default:
			return mcpTextResult("Unknown action: "+act, true)
		}

	case "tiiny_generate_image":
		prompt, _ := args["prompt"].(string)
		model, _ := args["model"].(string)
		size, _ := args["size"].(string)
		if strings.TrimSpace(prompt) == "" {
			return mcpTextResult("Missing required argument: prompt", true)
		}
		if strings.TrimSpace(model) == "" {
			model = b.pickInstalledModelByType(ctx, "text-to-image", "image")
		}
		if strings.TrimSpace(model) == "" {
			return mcpTextResult("No image generation model installed on Tiiny (pass model explicitly)", true)
		}
		if strings.TrimSpace(size) == "" {
			size = "512x512"
		}
		b.ensureModelRunning(ctx, model)
		body, _ := json.Marshal(map[string]any{"model": model, "prompt": prompt, "n": 1, "size": size})
		code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/images/generations", b.openaiURL.Host, body)
		if err != nil || code >= 400 {
			return mcpTextResult(fmt.Sprintf("Image generation failed (http=%d err=%v): %s", code, err, string(raw)), true)
		}
		return mcpTextResult(fmt.Sprintf("Generated image (%d bytes) with model %s", len(raw), model), false)

	case "tiiny_tts":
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
		code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/audio/speech", b.openaiURL.Host, body)
		if err != nil || code >= 400 {
			return mcpTextResult(fmt.Sprintf("TTS failed (http=%d err=%v): %s", code, err, string(raw)), true)
		}
		return mcpTextResult(fmt.Sprintf("Synthesized %d audio bytes with model %s", len(raw), model), false)

	case "tiiny_model_test":
		suite, _ := args["suite"].(string)
		if suite == "" {
			suite = "smoke"
		}
		rawModels, _ := args["models"].([]any)
		models := make([]string, 0, len(rawModels))
		for _, m := range rawModels {
			if s, ok := m.(string); ok && strings.TrimSpace(s) != "" {
				models = append(models, strings.TrimSpace(s))
			}
		}
		if len(models) == 0 {
			return mcpTextResult("Missing required argument: models", true)
		}
		body, _ := json.Marshal(map[string]any{"suite": suite, "models": models})
		req := httptest.NewRequest(http.MethodPost, "/router/modeltest", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if b.cfg.BridgeToken != "" {
			req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
		}
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		return mcpTextResult(rec.Body.String(), rec.Code >= 400)

	case "job_status", "job_result":
		id, _ := args["job_id"].(string)
		j, ok := loadAgentJobCheckpoint(id)
		if !ok {
			return mcpTextResult("job not found: "+id, true)
		}
		out, _ := json.MarshalIndent(j, "", "  ")
		return mcpTextResult(string(out), false)
	case "agent_run":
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
	case "local_agent_task":
		return mcpTextResult("local_agent_task requires `tiiny-bridge --mcp-stdio --mcp-url ...` so PC read-only tools run under the project root", true)
	default:
		if isLocalTokenTool(name) {
			return executeLocalMCPTool(ctx, resolveProjectRoot(), name, args, b.runBridgeChatForLocalMCP, b.tokens)
		}
		return mcpTextResult("Unknown tool: "+name, true)
	}
}

func (b *Bridge) executeMCPChat(ctx context.Context, args map[string]any) map[string]any {
	prompt, _ := args["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return mcpTextResult("Missing required argument: prompt", true)
	}
	model, _ := args["model"].(string)
	if model == "" {
		model = b.tgPickModel(ctx)
	}
	if model == "" {
		return mcpTextResult("No model specified and no active model detected on Tiiny.", true)
	}
	release, ok := b.acquireInferenceSlot(ctx)
	if !ok {
		return mcpTextResult("Cancelled while waiting in NPU queue", true)
	}
	defer release()
	b.ensureModelRunning(ctx, model)

	var msgs []map[string]string
	if sys, _ := args["system"].(string); strings.TrimSpace(sys) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": sys})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": prompt})

	reqMap := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   false,
	}
	if mt := int(int64FromAny(args["max_tokens"])); mt > 0 {
		reqMap["max_tokens"] = mt
	}
	if b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0 {
		applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars)
	}

	body, _ := json.Marshal(reqMap)
	code, raw, err := b.tgCallTiiny(ctx, http.MethodPost, "/v1/chat/completions", b.openaiURL.Host, body)
	if err != nil {
		return mcpTextResult("Tiiny error: "+err.Error(), true)
	}
	if code >= 400 {
		return mcpTextResult(fmt.Sprintf("HTTP %d: %s", code, string(raw)), true)
	}
	b.tokens.RecordUsageFromBytes(raw)
	reply := extractChatContent(raw)
	if reply == "" {
		reply = "(Empty model response)"
	}
	return mcpTextResult(reply, false)
}

func (b *Bridge) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req mcpRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, mcpResponse{
			JSONRPC: "2.0",
			Error:   map[string]any{"code": -32700, "message": "Parse error: " + err.Error()},
		})
		return
	}
	if req.Method == "tools/call" && !b.mcpAdminAuthorized(r) {
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if mcpToolSideEffect(name, args) {
			writeJSON(w, http.StatusOK, mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  mcpPermissionDenied(name),
			})
			return
		}
	}
	resp := b.dispatchMCP(r.Context(), req)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func runMCPStdio(b *Bridge, remoteURL, bridgeToken string) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	client := &http.Client{Timeout: 245 * time.Second}

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if remoteURL != "" {
			var req mcpRequest
			if err := json.Unmarshal(line, &req); err == nil && req.Method == "tools/call" {
				name, _ := req.Params["name"].(string)
				args, _ := req.Params["arguments"].(map[string]any)
				if isLocalTokenTool(name) {
					if name == "local_agent_task" {
						res := executeLocalAgentTaskMCP(context.Background(), client, remoteURL, bridgeToken, resolveProjectRoot(), args, b.tokens)
						out, _ := json.Marshal(mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})
						fmt.Println(string(out))
						continue
					}
					res := executeLocalMCPTool(context.Background(), resolveProjectRoot(), name, args, func(c context.Context, model, sys, prompt string, maxTok int) (string, error) {
						return runRemoteChatCompletions(c, client, remoteURL, bridgeToken, model, sys, prompt, maxTok)
					}, b.tokens)
					out, _ := json.Marshal(mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})
					fmt.Println(string(out))
					continue
				}
			}
			respBytes, err := forwardMCPHTTP(client, remoteURL, bridgeToken, line)
			if err != nil {
				errResp, _ := json.Marshal(mcpResponse{
					JSONRPC: "2.0",
					Error:   map[string]any{"code": -32603, "message": err.Error()},
				})
				fmt.Println(string(errResp))
				continue
			}
			if len(bytes.TrimSpace(respBytes)) > 0 {
				fmt.Println(string(bytes.TrimSpace(respBytes)))
			}
			continue
		}

		var req mcpRequest
		if err := json.Unmarshal(line, &req); err != nil {
			errResp, _ := json.Marshal(mcpResponse{
				JSONRPC: "2.0",
				Error:   map[string]any{"code": -32700, "message": "Parse error: " + err.Error()},
			})
			fmt.Println(string(errResp))
			continue
		}
		resp := b.dispatchMCP(context.Background(), req)
		if resp != nil {
			out, _ := json.Marshal(resp)
			fmt.Println(string(out))
		}
	}
}

func forwardMCPHTTP(client *http.Client, remoteURL, bridgeToken string, body []byte) ([]byte, error) {
	target := strings.TrimRight(remoteURL, "/")
	if !strings.HasSuffix(target, "/mcp") {
		target += "/mcp"
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if bridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+bridgeToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return nil, nil
	}
	return io.ReadAll(resp.Body)
}
