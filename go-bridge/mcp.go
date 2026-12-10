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

// mcpClientAllowedTools are the only tools a non-admin token may call over HTTP
// (tiiny_webapp_control list/running is handled separately). Everything else,
// including tools added later and unknown names, needs the admin bridge
// token: the local_* file tools would otherwise read the bridge host's own
// filesystem for any client.
var mcpClientAllowedTools = map[string]bool{
	"tiiny_health":      true,
	"tiiny_stats":       true,
	"tiiny_list_models": true,
	"tiiny_npu_status":  true,
	"tiiny_sys_status":  true,
	"tiiny_vault_query": true,
	"job_status":        true,
	"job_result":        true,
}

func mcpToolNeedsAdmin(name string, args map[string]any) bool {
	if mcpToolSideEffect(name, args) {
		return true
	}
	return name != "tiiny_webapp_control" && !mcpClientAllowedTools[name]
}

func (b *Bridge) mcpAdminAuthorized(r *http.Request) bool {
	if b.cfg.BridgeToken == "" {
		return false
	}
	token := extractClientBearerOrKey(r)
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(b.cfg.BridgeToken)) == 1
}

func mcpPermissionDenied(name string) map[string]any {
	return mcpTextResult("permission_error: admin bridge token is required for MCP tool "+name, true)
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
	kind, ok := mcpToolKinds[name]
	if !ok {
		if isLocalTokenTool(name) {
			return executeLocalMCPTool(ctx, localToolRootFor(ctx), name, args, b.runBridgeChatForLocalMCP, b.tokens)
		}
		return mcpTextResult("Unknown tool: "+name, true)
	}
	handlers := [...]mcpToolHandler{
		b.executeMCPRouteSet,
		b.executeMCPHealth,
		b.executeMCPStats,
		b.executeMCPListModels,
		b.executeMCPModelControl,
		b.executeMCPChat,
		b.executeMCPNPUStatus,
		b.executeMCPVaultQuery,
		b.executeMCPSysStatus,
		b.executeMCPWebAppControl,
		b.executeMCPGenerateImage,
		b.executeMCPTTS,
		b.executeMCPModelTest,
		b.executeMCPJobStatus,
		b.executeMCPAgentRun,
		b.executeMCPLocalAgentTask,
	}
	return handlers[kind](ctx, args)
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
		if mcpToolNeedsAdmin(name, args) {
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
		// Local stdio: the caller is the user who started the process.
		resp := b.dispatchMCP(withAgentAdmin(withLocalStdioCaller(context.Background())), req)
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
