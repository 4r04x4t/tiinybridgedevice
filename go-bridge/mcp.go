package main

import (
	"bufio"
	"bytes"
	"context"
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
	// hasID records that the message carried an "id" member, even a null
	// one. A message without it is a notification and never gets a reply.
	hasID bool
}

func (r *mcpRequest) UnmarshalJSON(data []byte) error {
	type wire mcpRequest // same fields, no UnmarshalJSON: avoids recursion
	var message struct {
		wire
		RawID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(data, &message); err != nil {
		return err
	}
	*r = mcpRequest(message.wire)
	r.hasID = len(message.RawID) > 0
	if r.hasID {
		return json.Unmarshal(message.RawID, &r.ID)
	}
	return nil
}

func (r mcpRequest) isNotification() bool {
	return !r.hasID && r.ID == nil
}

// mcpResponse always carries "id": JSON-RPC wants "id": null on a reply to a
// message whose id could not be read.
type mcpResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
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
					"model":      mcpChatModelProperty(),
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
					"name":   map[string]any{"type": "string", "description": "WebApp container name as shown by list (required for start/stop)"},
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
					"models": mcpChatModelsProperty(),
				},
				"required": []string{"models"},
			},
		},
		{
			"name":        "tiiny_hf_pull",
			"description": "Pull a single-file GGUF model from Hugging Face onto the Tiiny (POST /router/hf/ollama/pull). Admin only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"model":          map[string]any{"type": "string", "description": "hf.co/<owner>/<repo>[:<quant>]"},
					"skip_preflight": map[string]any{"type": "boolean"},
				},
				"required": []string{"model"},
			},
		},
		{
			"name":        "tiiny_hf_delete",
			"description": "Delete a pulled hf.co model from the Tiiny (DELETE /router/hf/ollama/delete). Admin only.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"model": map[string]any{"type": "string", "description": "hf.co/<owner>/<repo>:<tag>"}},
				"required":   []string{"model"},
			},
		},
		{
			"name":        "tiiny_hf_ps",
			"description": "List the hf.co models loaded in RAM in the Tiiny's Ollama (GET /router/hf/ollama/ps): size, size_vram, expires_at. Check before a chat with an hf.co model. Admin only.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "tiiny_hf_load",
			"description": "Load an hf.co model into the Tiiny's RAM and keep it there (POST /router/hf/ollama/load); returns once loaded, which can take minutes on the CPU. Use before tiiny_chat with a large hf.co model. Admin only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"model":      map[string]any{"type": "string", "description": "hf.co/<owner>/<repo>:<tag>"},
					"keep_alive": map[string]any{"type": "string", "description": "How long to keep it loaded, e.g. 30m (default), 2h, -1 = until unloaded"},
				},
				"required": []string{"model"},
			},
		},
		{
			"name":        "tiiny_hf_unload",
			"description": "Unload an hf.co model from the Tiiny's RAM (POST /router/hf/ollama/unload, keep_alive 0) to make room for another model; all=true unloads every loaded Ollama model. Admin only.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"model": map[string]any{"type": "string", "description": "hf.co/<owner>/<repo>:<tag>"},
					"all":   map[string]any{"type": "boolean", "description": "Unload every loaded Ollama model"},
				},
			},
		},
		{
			"name":        "tiiny_memory",
			"description": "Memory overview of the Tiiny for hf.co models (GET /router/hf/memory): total/used/free RAM, loaded Ollama models with sizes, running NPU models and web apps, and what --hf-make-room could free in each mode. Admin only.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "agent_run",
			"description": "Run a named bridge agent (default: web) with a task and return the trace result.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"agent": map[string]any{"type": "string"},
					"task":  map[string]any{"type": "string"},
					"model": mcpChatModelProperty(),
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
			"destructiveHint": name == "route_set" || name == "tiiny_model_control" || name == "tiiny_webapp_control" || name == "tiiny_hf_delete" || name == "tiiny_hf_unload",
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
	"tiiny_hf_pull":        true,
	"tiiny_hf_delete":      true,
	"tiiny_hf_load":        true,
	"tiiny_hf_unload":      true,
}

func mcpToolSideEffect(name string, args map[string]any) bool {
	if staticMCPSideEffectTools[name] || isExtMCPToolName(name) {
		return true // an external tool may do anything on its server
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
	if req.isNotification() {
		return nil // nothing here acts on a notification, and none gets a reply
	}
	switch req.Method {
	case "initialize":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
				"serverInfo":      map[string]any{"name": "tiiny-bridge", "version": bridgeVersion},
			},
		}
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
	case "resources/read":
		return b.mcpReadResource(req)
	case "prompts/get":
		return b.mcpGetPrompt(req)
	case "tools/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": append(mcpToolList(), mcpExtToolDefs(ctx)...)},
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
		if isExtMCPToolName(name) {
			return executeExtMCPToolMCP(ctx, name, args)
		}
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
		b.executeMCPHFPull,
		b.executeMCPHFDelete,
		b.executeMCPHFPS,
		b.executeMCPHFLoad,
		b.executeMCPHFUnload,
		b.executeMCPMemory,
	}
	result := b.nameClosedDiskInTool(handlers[kind](ctx, args))
	auditMCPTool(name, args, result)
	return result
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
	if mt := intFromAnyClamped(args["max_tokens"]); mt > 0 {
		reqMap["max_tokens"] = mt
	}
	if b.cfg.MaxOutputTokens > 0 || b.cfg.MaxContextChars > 0 {
		applyTokenGuardrails(reqMap, b.cfg.MaxOutputTokens, b.cfg.MaxContextChars)
	}

	body, _ := json.Marshal(reqMap)
	code, raw, err := b.mcpModelChat(ctx, model, body)
	if err != nil {
		return mcpTextResult(mcpChatErrorText("Tiiny error: ", err), true)
	}
	if code >= 400 {
		return mcpTextResult(fmt.Sprintf("HTTP %d: %s", code, string(raw)), true)
	}
	b.tokens.RecordUsageFromBytes(raw)
	reply := extractChatContent(raw)
	if reply == "" {
		reply = "(Empty model response)"
	}
	if freed := jsonStringField(raw, "tiiny_freed"); freed != "" {
		reply += "\n\n[tiiny-bridge freed memory for this model: " + freed + "]"
	}
	return mcpTextResult(reply, false)
}

// maxMCPMessageBytes bounds one JSON-RPC message in either direction.
const maxMCPMessageBytes = 4 << 20

// JSON-RPC 2.0 error codes used by the MCP server.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcInternalError  = -32603
)

// mcpErrorResponse builds an error reply. id is nil when the request could
// not be read, which the encoder writes as the "id": null the protocol asks for.
func mcpErrorResponse(id any, code int, message string) *mcpResponse {
	return &mcpResponse{JSONRPC: "2.0", ID: id, Error: map[string]any{"code": code, "message": message}}
}

// parseMCPMessage decodes one JSON-RPC message. A batch array is refused with
// a clear error instead of a misleading parse error: this server handles one
// request per message.
func parseMCPMessage(raw []byte) (mcpRequest, *mcpResponse) {
	var req mcpRequest
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return req, mcpErrorResponse(nil, rpcInvalidRequest, "Invalid Request: JSON-RPC batch arrays are not supported; send one request per message")
	}
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return req, mcpErrorResponse(nil, rpcParseError, "Parse error: "+err.Error())
	}
	return req, nil
}

func (b *Bridge) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxMCPMessageBytes+1))
	if err != nil || len(raw) > maxMCPMessageBytes {
		writeJSON(w, http.StatusBadRequest, mcpErrorResponse(nil, rpcInvalidRequest, "Invalid Request: message is unreadable or too large"))
		return
	}
	if b.refuseTooManyJSONValues(w, r, raw) {
		return
	}
	req, invalid := parseMCPMessage(raw)
	if invalid != nil {
		writeJSON(w, http.StatusBadRequest, invalid)
		return
	}
	if req.isNotification() {
		w.WriteHeader(http.StatusAccepted) // a notification never gets a reply
		return
	}
	if mcpAgentMethods[req.Method] && !b.callerIsAdmin(r) {
		writeJSON(w, http.StatusOK, mcpMethodDenied(req))
		return
	}
	ctx := withExtAuditOrigin(r.Context(), r)
	if req.Method == "tools/call" && !b.callerIsAdmin(r) {
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if mcpToolNeedsAdmin(name, args) {
			auditExtMCPCall(ctx, name, "denied")
			writeJSON(w, http.StatusOK, mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: mcpPermissionDenied(name)})
			return
		}
	}
	resp := b.dispatchMCP(withMCPCallerAdmin(ctx, b.callerIsAdmin(r)), req)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// mcpStdioProxy serves MCP over stdin/stdout: locally when remoteURL is
// empty, otherwise by forwarding to a bridge over HTTP while the local_*
// file tools still run on this machine.
type mcpStdioProxy struct {
	bridge    *Bridge
	client    *http.Client
	remoteURL string
	token     string
}

func runMCPStdio(b *Bridge, remoteURL, bridgeToken string) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), maxMCPMessageBytes)
	proxy := &mcpStdioProxy{bridge: b, client: &http.Client{Timeout: mcpStdioProxyTimeout}, remoteURL: remoteURL, token: bridgeToken}
	for scanner.Scan() {
		if out := proxy.handleLine(scanner.Bytes()); out != nil {
			fmt.Println(string(out))
		}
	}
}

// handleLine returns the single-line reply to one message, or nil when the
// message needs none. Every request gets a reply that carries its id, also
// when the bridge is unreachable or answers with a plain HTTP error: a client
// that never sees its id answered waits forever.
func (p *mcpStdioProxy) handleLine(line []byte) []byte {
	if len(bytes.TrimSpace(line)) == 0 {
		return nil
	}
	req, invalid := parseMCPMessage(line)
	if invalid != nil {
		return marshalMCPResponse(invalid)
	}
	if p.remoteURL == "" {
		// Local stdio: the caller is the user who started the process.
		ctx := withAgentAdmin(withLocalStdioCaller(context.Background()))
		return marshalMCPResponse(p.bridge.dispatchMCP(ctx, req))
	}
	if req.isNotification() {
		_, _, _ = forwardMCPHTTP(p.client, p.remoteURL, p.token, line)
		return nil
	}
	if result := p.runLocalTool(req); result != nil {
		return marshalMCPResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
	}
	return p.forward(req, line)
}

func marshalMCPResponse(resp *mcpResponse) []byte {
	if resp == nil {
		return nil
	}
	out, _ := json.Marshal(resp)
	return out
}

// runLocalTool runs a local_* tool on this machine against the remote model.
// It returns nil for every other message.
func (p *mcpStdioProxy) runLocalTool(req mcpRequest) map[string]any {
	name, _ := req.Params["name"].(string)
	if req.Method != "tools/call" || !isLocalTokenTool(name) {
		return nil
	}
	args, _ := req.Params["arguments"].(map[string]any)
	var stats *TokenStats
	if p.bridge != nil {
		stats = p.bridge.tokens
	}
	ctx := context.Background()
	if name == "local_agent_task" {
		return executeLocalAgentTaskMCP(ctx, p.client, p.remoteURL, p.token, resolveProjectRoot(), args, stats)
	}
	chat := func(c context.Context, model, system, prompt string, maxTokens int) (string, error) {
		return runRemoteChatCompletions(c, p.client, p.remoteURL, p.token, model, system, prompt, maxTokens)
	}
	return executeLocalMCPTool(ctx, resolveProjectRoot(), name, args, chat, stats)
}

// forward sends a request to the remote bridge and returns its JSON-RPC
// reply. Anything else that comes back (a 401 or 429 body, an HTML error
// page, a transport error) is turned into a JSON-RPC error for this request.
func (p *mcpStdioProxy) forward(req mcpRequest, line []byte) []byte {
	status, body, err := forwardMCPHTTP(p.client, p.remoteURL, p.token, line)
	if err != nil {
		return marshalMCPResponse(mcpErrorResponse(req.ID, rpcInternalError, "bridge unreachable: "+err.Error()))
	}
	if reply, ok := compactJSONRPCReply(body); ok {
		return reply
	}
	detail := limitString(strings.Join(strings.Fields(string(body)), " "), 300)
	return marshalMCPResponse(mcpErrorResponse(req.ID, rpcInternalError, fmt.Sprintf("bridge HTTP %d: %s", status, detail)))
}

// compactJSONRPCReply accepts a body only when it is a JSON-RPC 2.0 response
// and returns it on one line, as the stdio framing needs.
func compactJSONRPCReply(body []byte) ([]byte, bool) {
	var probe struct {
		JSONRPC string          `json:"jsonrpc"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &probe) != nil || probe.JSONRPC != "2.0" || (len(probe.Result) == 0 && len(probe.Error) == 0) {
		return nil, false
	}
	var out bytes.Buffer
	if json.Compact(&out, body) != nil {
		return nil, false
	}
	return out.Bytes(), true
}

func forwardMCPHTTP(client *http.Client, remoteURL, bridgeToken string, body []byte) (int, []byte, error) {
	target := strings.TrimRight(remoteURL, "/")
	if !strings.HasSuffix(target, "/mcp") {
		target += "/mcp"
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if bridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+bridgeToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPMessageBytes))
	return resp.StatusCode, raw, err
}

// mcpStdioProxyTimeout bounds one forwarded /mcp call from --mcp-stdio. It
// must outlast the longest call the bridge itself allows: an external MCP
// tool (a PC runner command) may take extTimeoutMax seconds.
const mcpStdioProxyTimeout = (extTimeoutMax + 40) * time.Second
