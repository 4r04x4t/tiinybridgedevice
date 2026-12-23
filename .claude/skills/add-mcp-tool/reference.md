# add-mcp-tool reference

Symbols, not line numbers: line numbers drift. Find a symbol with
`rg -n 'symbolName' go-bridge/` and read only the range you need.

## Worked example 1: read-only tool `tiiny_stats`

1. **Listed** in `mcpToolList()` (go-bridge/mcp.go) with
   `"inputSchema": {"type": "object", "properties": {}}` (no arguments).
2. **Annotations**: the loop at the end of `mcpToolList()` sets
   `readOnlyHint = !mcpToolSideEffect("tiiny_stats", nil)` = true, and
   `destructiveHint` false (name not in the hard-coded list).
3. **Gate**: not in `staticMCPSideEffectTools`; present in
   `mcpClientAllowedTools`, so `mcpToolNeedsAdmin` is false. A client or
   ephemeral token may call it over HTTP.
4. **HTTP path**: `ServeHTTP` (main.go) -> `handleBridgeAuthentication` ->
   `handleImmediateBridgeRoute` (http_dispatch.go) -> `handleMCPHTTP`
   (mcp.go) -> `dispatchMCP` `tools/call` -> `executeMCPTool`.
5. **Dispatch**: `mcpToolKinds["tiiny_stats"]` = `mcpToolStats` (third
   constant) -> third entry of `handlers` = `b.executeMCPStats`
   (mcp_tool_handlers.go), which returns `b.tokens.Snapshot()` encoded with
   `json.MarshalIndent` (two-space indent) via `mcpTextResult(..., false)`.
6. **Test**: `TestMCPClientTokenIsLimitedToAllowlistedTools`
   (mcp_security_test.go) calls it with the client token and expects no
   `permission_error`; it also checks that every allowlisted name is listed
   and does not need admin.
7. **Docs**: "Any client token" list in go-bridge/mcp-setup.md and in
   skills/tiiny-client-setup/SKILL.md section 6; SPEC.md "MCP Tools" item.

## Worked example 2: admin tool `route_set`

1. **Listed** in `mcpToolList()` with properties `client` (string), `mode`
   (enum `local`, `cloud`, `auto`), `for` (string, Go duration) and
   `"required": ["client", "mode"]`.
2. **Annotations**: in `staticMCPSideEffectTools`, so `readOnlyHint` false;
   named in the `destructiveHint` list.
3. **Gate**: `mcpToolSideEffect` true, so `mcpToolNeedsAdmin` true. Over HTTP
   without the admin token, `handleMCPHTTP` returns HTTP 200 with the result
   of `mcpPermissionDenied("route_set")`:
   `permission_error: admin bridge token is required for MCP tool route_set`.
4. **Dispatch** (admin token, open mode, or stdio): `mcpToolKinds` ->
   `mcpToolRouteSet` (first constant) -> `b.executeMCPRouteSet`, which reads
   `client`, `mode`, optional `for` (refuses a non-string `for`), calls
   `b.routes.Set` and returns the route as JSON, or `isError: true` with
   the error text.
5. **Test**: `TestMCPSideEffectPermissionsCoverAllTools` has the case
   `{"route_set", {"client": "codex", "mode": "invalid"}}`: the admin token is
   not denied; the client token and an ephemeral token
   (`issueEphemeralToken`) get `permission_error`. The test also fails when a
   name in `staticMCPSideEffectTools` has no case.
6. **Docs**: "Admin token only" lists in the same three files.

## Steps for a new bridge tool (kind-dispatched)

1. Schema in `mcpToolList()` (before the `append` of
   `mcpLocalTokenToolDefs()`): `name`, one-line `description`,
   `inputSchema` with `type: object`, `properties`, `required`.
2. New `mcpToolKind` constant at the end of the `const` block in
   mcp_tool_handlers.go, a `mcpToolKinds` entry, and the handler at the same
   position at the end of the `handlers` array in `executeMCPTool`.
3. Handler `func (b *Bridge) executeMCPXxx(ctx context.Context, args
   map[string]any) map[string]any` in mcp_tool_handlers.go: check required
   arguments first (`Missing required argument: <name>`), call the device
   with existing helpers (`callDevice`, `callDeviceQuery`, `tgCallTiiny`,
   `tgCallTiinyLimit`), return `mcpTextResult`.
4. Gate: side effect -> `staticMCPSideEffectTools` (+ `destructiveHint` if it
   stops or deletes); open read-only -> `mcpClientAllowedTools`; otherwise
   nothing (admin by default). The same gate applies to agent runs
   (`agentToolDenial`), and `buildAgentToolSchemas` passes your
   `description` and `inputSchema` to agents, so keep both exact.
5. Egress: `agentEgressTools` (agent_privilege.go) lists the agent tools
   that reach the network (`web_search`, `web_fetch`, `http_request`) and
   blocks them in offline or local-egress runs. No MCP tool is in it today;
   a tool that reaches the internet needs an owner decision about it.
6. Tests, docs, CHANGELOG, `check-tools.sh`.

## Steps for a new `local_*` tool

1. Schema in `mcpLocalTokenToolDefs()`.
2. Name in the `isLocalTokenTool` switch.
3. A `case` in `executeLocalMCPTool`: read through the bounded helpers, set
   `rawInput`, `system`, `prompt`; the shared tail calls `chatFn`, records
   saved tokens (`stats.RecordSavedTokens`) and returns `result`,
   `local_tokens`, `estimated_cloud_tokens_saved`.
4. No gate entry needed: not allowlisted, so admin-only over HTTP.
5. If it reads files, add it to `TestLocalFileToolsNeedAnExplicitRootOverHTTP`
   (mcp_local_root_test.go).
6. If it can do nothing without a project root, add it to `agentFileTools`
   (agent_tools_unavailable.go): an agent run without `TIINY_MCP_ROOT` then
   reports `file tools are unavailable: set TIINY_MCP_ROOT`. Tools that also
   take text in their arguments (`local_log_digest`, `local_draft`) stay
   out. Pinned by agent_file_tools_root_test.go.

## Size caps

| Constant | Value | Where | Bounds |
|---|---|---|---|
| `maxMCPMessageBytes` | 4 MiB | mcp.go | one JSON-RPC message: HTTP body, stdio line, forwarded reply |
| `maxLocalFileBytes` | 256 KiB | mcp_local_tools.go | one file read by a `local_*` tool: the first part, for `local_log_digest` the last part |
| `maxLocalDirBytes` | 512 KiB | mcp_local_tools.go | directory read and grep output |
| `maxLocalInlineInputBytes` | 64 KiB | mcp_local_tools.go | `local_llm` prompt, `local_log_digest` `command_output` (keeps the last part) |
| `maxLocalDraftPaths`, `maxLocalDraftFileBytes`, `maxLocalDraftContextBytes` | 16 paths, 64 KiB per path, 256 KiB in all | mcp_local_tools.go (`readLocalDraftContext`) | `local_draft` `context_paths` (more paths or bytes is refused; a repeated path is read once); `task` is held to `maxLocalInlineInputBytes` |
| `tgMaxChatReplyBytes` | 1 MiB | telegram_media.go | chat reply kept by `executeMCPChat` and `runBridgeChatForLocalMCP`, and by detached Telegram jobs |
| `maxMCPResourcePromptBytes` and others | 16 KiB etc. | mcp_resources.go | `resources/*`, `prompts/*` replies |
| remote chat reply | 4 MiB | `runRemoteChatCompletions` | stdio proxy chat reply |

## Tests that enumerate tools

| Test | File | What it pins |
|---|---|---|
| `TestMCPSideEffectPermissionsCoverAllTools` | mcp_security_test.go | every side-effect tool denied to client and ephemeral tokens, allowed to admin; a case for each `staticMCPSideEffectTools` entry |
| `TestMCPClientTokenIsLimitedToAllowlistedTools` | mcp_security_test.go | `local_*` and unknown names denied to a client token; allowlist entries listed and open |
| `TestMCPInitializeAndListTools` | main_test.go | `initialize` and `tools/list` over HTTP |
| `TestMCPCallTools` | main_test.go | calls through `POST /mcp` with a fake upstream |
| `TestMCPLocalTokenSavingTools` | main_test.go | the `local_*` names in `tools/list` and their runs |
| `TestLocalFileToolsNeedAnExplicitRootOverHTTP`, `...RejectTheFilesystemRoot`, `...StayInsideTheExplicitRoot`, `...DenySecretAndSystemPaths`, `TestLocalStdioCallerKeepsTheWorkingDirectoryAsRoot` | mcp_local_root_test.go | root and path safety |
| `TestMCPDeviceToolsReportFailuresAsErrors` | mcp_protocol_test.go | device failure -> `isError: true` |
| `TestMCPStdioProxyAlwaysAnswersWithTheRequestID` | mcp_protocol_test.go | stdio proxy replies |
| `TestMCPHealthReportsRecordedStateWithoutProbing` | mcp_health_passive_test.go | open tools do not probe on demand |
| `TestFileAgentsSayWhenTheyHaveNoRoot`, `TestFileAgentsWithARootRunUnchanged`, `TestAgentsWithoutFileToolsNeedNoRoot`, `TestMissingRootDirectoryIsNotUsable` | agent_file_tools_root_test.go | `agentFileTools` notice when an agent run has no `TIINY_MCP_ROOT` |
| `TestWebUIHasNoHandWrittenRouteCatalog` | webui_round2_test.go | only the old catalogue string (`tiiny_health, tiiny_stats` and a few markers) and the `listMcpTools` button; not other tool names |

Helpers: `callMCPTool(t, bridge, token, name, args)` posts `tools/call` to
`/mcp` with `Authorization: Bearer`; `mcpResultText(t, result)` returns the
first text item. Tokens in tests are placeholders such as `"admin-token"`.
