# Task Cards: Part U (U1–U10) — Bridge Agent Runtime

## U1 — Generic server-side agent loop
- **Goal:** Implement a unified multi-step agent loop (`agentLoop`) with tool registry, step/token/time budget, SSE step streaming, and prompt-injection data wrapping; expose via `tiiny-agent` / `tiiny-agent:<name>` on `/v1/chat/completions`, `/v1/responses`, `/anthropic/v1/messages`, MCP `agent_run`, Telegram `/agent`, and CLI `agent`; replace special-case `handleChatWithWebTools` with `web` agent.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U1`
- **Files:** `go-bridge/agent_runtime.go`, `go-bridge/webtools.go`, `go-bridge/main.go`, `go-bridge/mcp.go`, `go-bridge/cli.go`, `go-bridge/telegram_ext.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Multi-step tool execution with streaming SSE events and prompt-injection wrapper around tool outputs.
  - `tiiny-agent` alias works on OpenAI, Responses, and Anthropic endpoints.
- **Test Command:** `go test -count=1 -run 'TestAgentRuntimeLoop' ./...`

## U2 — Agents as data (`/router/agents` + WebUI Agents tab)
- **Goal:** Add `/router/agents` CRUD (admin scope) storing JSON agent definitions, integrate into `/router/config/export` & `import`, and add WebUI "Agents" tab (after `modern-web-guidance`).
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U2`
- **Files:** `go-bridge/agent_runtime.go`, `go-bridge/main.go`, `go-bridge/webui.html`, `go-bridge/webui-guidance.md`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Create, list, get, update, delete agent definitions with version field and config export/import.
- **Test Command:** `go test -count=1 -run 'TestAgentDefinitionsCRUD' ./...`

## U8 — Observability for agents
- **Goal:** Record bounded agent run traces with redacted tool args, request ID, tokens, duration, Markdown/JSON export, SSE live run stream, replay with another model, and Prometheus agent metrics.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U8`
- **Files:** `go-bridge/agent_runtime.go`, `go-bridge/logbuf.go`, `go-bridge/webui.html`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `/router/agents/runs` lists traces; `/router/agents/runs/<id>` exports JSON/Markdown; `/metrics` includes agent counters.
- **Test Command:** `go test -count=1 -run 'TestAgentTracesAndMetrics' ./...`

## U4 — Durable, long-running agent jobs
- **Goal:** Persist step checkpoints to state dir (`openWebUICredDir`/state), support resume/cancel, `job_status`/`job_result`, L-TG-1 human-in-the-loop approval gates for tools in `approvals`, and NPU priority queue integration.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U4`
- **Files:** `go-bridge/agent_jobs.go`, `go-bridge/mcp.go`, `go-bridge/telegram_ext.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Interrupted job resumes from saved step checkpoint; approval-gated tool pauses until approved/denied.
- **Test Command:** `go test -count=1 -run 'TestAgentDurableJobsAndApprovals' ./...`

## U3 — Triggers (schedule, webhook, Telegram, events, MCP)
- **Goal:** Support cron schedule, `POST /router/agents/<name>/run` webhook, Telegram `/agent` + forwarded content, bridge events (`device_down`, `import_finished`, `model_regression`, `vault_new`), and MCP `agent_run`.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U3`
- **Files:** `go-bridge/agent_triggers.go`, `go-bridge/agent_runtime.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Webhook, event bus trigger, and cron trigger dispatch agent runs cleanly.
- **Test Command:** `go test -count=1 -run 'TestAgentTriggers' ./...`

## U7 — Built-in agents
- **Goal:** Ship editable built-in definitions for `research`, `ops`, `briefing`, `model-scout`, `inbox`, `code-review`, `security-triage`, `telegram-assistant`, and `web`.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U7`
- **Files:** `go-bridge/agent_builtin.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - All 9 built-in agents loaded at startup, editable via `/router/agents`, and runnable.
- **Test Command:** `go test -count=1 -run 'TestBuiltinAgents' ./...`

## U6 — Tools agents can use (HTTP allowlist, external MCP, PC runner)
- **Goal:** Wire bridge tools + external MCP tools + strict allowlisted HTTP tool (SSRF-safe, never LAN/`:9891`), and opt-in `tiiny-bridge runner` PC runner (outbound to bridge, allowlisted commands, approval required, off by default, never shell on router).
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U6`
- **Files:** `go-bridge/agent_tools.go`, `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - HTTP tool blocks non-allowlisted hosts and private IPs; PC runner executes only allowlisted commands.
- **Test Command:** `go test -count=1 -run 'TestAgentExternalToolsAndRunner' ./...`

## U5 — Multi-agent patterns
- **Goal:** Support `planner -> workers -> reviewer`, optional hybrid planner via `T-AG-3` (off by default), and opt-in `debate/verify` mode with cost reporting.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U5`
- **Files:** `go-bridge/agent_patterns.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Planner splits task, workers execute sequentially, reviewer verifies; debate mode compares 2 models + judge.
- **Test Command:** `go test -count=1 -run 'TestMultiAgentPatterns' ./...`

## U9 — Interoperability (Responses, MCP resources/prompts, A2A, Tiiny store)
- **Goal:** Expose agent definitions as MCP resources and tasks as prompts, add A2A `/.well-known/agent.json` card & task endpoint, and inventory Tiiny `agents.*` / `p8800.*` APIs.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U9`
- **Files:** `go-bridge/agent_interop.go`, `go-bridge/mcp.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `/.well-known/agent.json` returns valid agent card; MCP `resources/list` and `prompts/list` return agent items.
- **Test Command:** `go-bridge/main_test.go` (`TestAgentInterop`)

## U10 — Safety rules for the runtime
- **Goal:** Enforce default-deny tool allowlists, max recursion depth, `X-EGRESS: local` enforcement (blocking web/http tools), secret redaction in traces/prompts, and bounded queues/traces.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#U10`
- **Files:** `go-bridge/agent_runtime.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `egress: local` blocks `web_search`/`web_fetch`/`http_request`; depth limit halts recursion; secrets redacted from traces.
- **Test Command:** `go test -count=1 -run 'TestAgentSafetyRules' ./...`
