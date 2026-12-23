---
name: add-mcp-tool
description: Add or change a tool of the tiiny-bridge MCP server (POST /mcp and --mcp-stdio) end to end - list entry and inputSchema, handler, admin gate (HTTP and agent runs), stdio behaviour, size caps, docs and tests. Use when adding a new tiiny_* or local_* MCP tool, changing a tool's arguments or schema, deciding whether a tool may be called with a client or ephemeral token or needs the admin token, or when a tool you added or changed answers "Unknown tool" or "permission_error". Includes a read-only check-tools.sh that cross-checks the tool tables, the gate and the docs.
---

# Add or change an MCP tool (go-bridge)

Read [AGENTS.md](../../../AGENTS.md) first. Code style is
[agile-clean-code](../../../skills/agile-clean-code/SKILL.md): tables, not
`if` chains. Worked traces, caps and test list: [reference.md](reference.md).
Only calling tools and getting `permission_error` with a client token? Read
`go-bridge/mcp-setup.md` ("Any client token" / "Admin token only"), not this.

## Where a tool lives

| Piece | File | Symbol |
|---|---|---|
| List entry + `inputSchema` (bridge tools) | `go-bridge/mcp.go` | `mcpToolList()` |
| List entry + `inputSchema` (`local_*`) | `go-bridge/mcp_local_tools.go` | `mcpLocalTokenToolDefs()` |
| `readOnlyHint` / `destructiveHint` | `go-bridge/mcp.go` | loop at the end of `mcpToolList()` |
| Name -> kind, kind -> handler | `go-bridge/mcp_tool_handlers.go`, `mcp.go` | `mcpToolKind` consts, `mcpToolKinds`, `handlers` array in `executeMCPTool` |
| `local_*` dispatch | `go-bridge/mcp_local_tools.go` | `isLocalTokenTool`, `executeLocalMCPTool` switch |
| Admin gate | `go-bridge/mcp.go` | `staticMCPSideEffectTools`, `mcpToolSideEffect`, `mcpClientAllowedTools`, `mcpToolNeedsAdmin` |
| Who is admin | `go-bridge/main.go` | `callerIsAdmin`, `isAdminRequest`, `bridgeAuthConfigured` |
| Agent exposure | `agent_runtime.go`, `agent_privilege.go`, `agent_tools_unavailable.go` | `buildAgentToolSchemas`, `agentToolAllowed`, `executeAgentTool`, `agentToolDenial`, `agentFileTools`, `agentEgressTools` |

The `handlers` array is indexed by kind: constant `mcpToolX` must sit at the
position of `b.executeMCPX`. A new bridge tool needs a constant, a
`mcpToolKinds` entry and a handler at the same position. `check-tools.sh`
compares the two lists name by name, in order.

## The admin gate (HTTP and agent runs)

- `handleMCPHTTP` (mcp.go) checks `tools/call` before dispatch: when
  `!b.callerIsAdmin(r)` and `mcpToolNeedsAdmin(name, args)`, it answers HTTP
  200 with a tool result `permission_error: admin bridge token is required
  for MCP tool <name>` (`mcpPermissionDenied`).
- `callerIsAdmin` is true only in open mode (no bridge, client or kiosk
  token configured) or with the admin bridge token (constant-time compare).
  Client tokens (`BRIDGE_CLIENT_TOKENS`) and ephemeral tokens
  (`/router/tokens/ephemeral`, `matchEphemeralToken`) are never admin.
- Agent runs use the same decision. `buildAgentToolSchemas` offers every
  `mcpToolList()` entry except `agent_run`, with its `description` and
  `inputSchema`, to an agent whose definition lists the tool
  (`agentToolAllowed`). `executeAgentTool` -> `agentToolDenial` refuses with
  `permission_error: this tool needs the admin bridge token; the run was
  started without it` when `mcpToolNeedsAdmin` is true and the run is not
  admin. Runs start from `/a2a/tasks`, triggers, durable jobs, Telegram and
  the `agent_run` tool.
- **Default is admin.** `mcpClientAllowedTools` is an allowlist. Add a tool
  only when it is read-only, starts no device work or probe on demand (see
  `executeMCPHealth`), and shows a caller only its own data (as
  `executeMCPJobStatus` does with `agentJobVisibleTo`).
- A tool that changes anything goes into `staticMCPSideEffectTools`. That
  sets `readOnlyHint: false` and forces admin even if it were allowlisted.
- Per-argument rules: only `tiiny_webapp_control` has one (`list`/`running`
  are read-only, in `mcpToolSideEffect`). Its name is also hard-coded in
  `mcpToolNeedsAdmin`, `agentToolUnavailableReason` and `check-tools.sh`
  (gate `split`); a new split tool needs all of those too.
- `destructiveHint` is a name list in `mcpToolList()`: extend it for a tool
  that stops, replaces or deletes something. (`resources/read` and
  `prompts/get` have their own gate, `mcpAgentMethods` in mcp_resources.go.)

## Stdio versus HTTP

- `POST /mcp` is served by `handleImmediateBridgeRoute` (http_dispatch.go)
  after bridge authentication; body capped at `maxMCPMessageBytes` (4 MiB).
- `--mcp-stdio` (main.go calls `runMCPStdio`) without `--mcp-url`: every
  message goes to `dispatchMCP` with `withAgentAdmin(withLocalStdioCaller(...))`.
  No admin gate: the caller is the user who started the process.
- `--mcp-stdio --mcp-url URL` (or env `TIINY_MCP_URL`): `local_*` tools run
  on the PC (`runLocalTool`, chat via `runRemoteChatCompletions`); every other
  message is forwarded to `URL/mcp` with `Authorization: Bearer` from
  `--bridge-token` / `BRIDGE_AUTH_TOKEN`, so the remote gate applies.
- `local_agent_task` works only in that last mode
  (`executeLocalAgentTaskMCP` -> `runLocalAgentTask` in local_hook.go).
  Everywhere else (HTTP, stdio without `--mcp-url`) the kind handler
  `executeMCPLocalAgentTask` answers with `isError: true`:

  ```text
  local_agent_task requires `tiiny-bridge --mcp-stdio --mcp-url ...` so PC read-only tools run under the project root
  ```

## local_* tools: root and path safety

- Root: `localToolRootFor(ctx)`. Stdio caller: `TIINY_MCP_ROOT`, else the
  working directory (`resolveProjectRoot`); an `agent_run` started over
  local stdio inherits that. HTTP and other agent runs on the bridge: only
  an explicit `TIINY_MCP_ROOT`; empty means every file access is refused
  (`local file tools are disabled on the bridge host: set TIINY_MCP_ROOT ...`).
- Read files only through `readProjectFileBounded`, `readProjectLogTail`,
  `readProjectDirBounded`, `grepProjectBounded` (or check with
  `safeProjectPath`). They refuse `/` as root, paths that escape the root
  (after symlinks), `.git`/`.ssh`/`.gnupg`, `.env`, `.envrc`, `.env.*`, key
  and credential names, `/proc` `/sys` `/dev`, and non-regular files. Never
  `os.ReadFile`.
- A new `local_*` name must be in all three: `mcpLocalTokenToolDefs`,
  `isLocalTokenTool` (else the stdio proxy forwards it and the server says
  `Unknown tool`), and a `case` in `executeLocalMCPTool`. Do not add it to
  `mcpToolKinds` (only `local_agent_task` is there, for the refusal). If it
  needs files to do anything, add it to `agentFileTools`.

## Results and size

- Return `mcpTextResult(text, isErr)`: a failure is `isErr=true` with a short
  reason, never a panic; device HTTP `>= 400` is an error too. Do not change
  the JSON-RPC error codes in mcp.go.
- Bound every read with the caps in [reference.md](reference.md#size-caps);
  read numbers with `int64FromAny`; inference goes through
  `acquireInferenceSlot` and `applyTokenGuardrails`, like `executeMCPChat`.
  32-bit and memory rules: [mips-router-budget](../mips-router-budget/SKILL.md).

## Docs to update (same change)

- The "Any client token" or "Admin token only" list in
  `go-bridge/mcp-setup.md` (plus its "`tools/list` returns N tools" count),
  `skills/tiiny-client-setup/SKILL.md` section 6 and `SPEC.md` ("MCP Tools").
- `CHANGELOG.md` `[Unreleased]` (AGENTS.md invariant 7).
- Do not write tool names into `go-bridge/webui.html`: it asks the server
  (`listMcpTools`). `TestWebUIHasNoHandWrittenRouteCatalog` only guards the
  old catalogue string; `check-tools.sh` warns on any tool name there.

## Tests to extend

Table and helpers: [reference.md](reference.md#tests-that-enumerate-tools).
Side-effect tool: a case in `TestMCPSideEffectPermissionsCoverAllTools`
(fails when a `staticMCPSideEffectTools` entry has none). New `local_*`:
`TestMCPLocalTokenSavingTools`. Rules: [go-bridge-tests](../go-bridge-tests/SKILL.md).

## Check

```sh
cd "$(git rev-parse --show-toplevel)"
sh .claude/skills/add-mcp-tool/check-tools.sh   # read-only; exit 0 = consistent
```

It prints each tool with its handler, gate and doc coverage. It fails on a
missing handler, a name missing from a doc, a tool whose gate does not
match the "any client token" list of each doc (split tools are skipped),
constants and handlers that differ in name or order, or a stale count in
mcp-setup.md. Then run one test and the gate with
[verify-gate](../verify-gate/SKILL.md) (e.g. `-run 'TestMCP|TestLocalFileTools'`).
Commit only when asked, with [commit-change](../commit-change/SKILL.md).
