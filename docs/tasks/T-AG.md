# Task Cards: Part T (T-AG-1..T-AG-8) — Offload/Replace Main Model in Agent Tools

## T-AG-4 — MCP tools that save main-model tokens
- **Goal:** Add token-saving local MCP tools (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm`) in `--mcp-stdio` with read-only project-root allowlist, secret-file exclusion, and `{local_tokens, estimated_cloud_tokens_saved}` reporting, plus `CLAUDE.md` snippet & `.claude/agents/local-reader.md`.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-4`
- **Files:** `go-bridge/mcp.go`, `go-bridge/mcp_local_tools.go`, `go-bridge/main_test.go`, `CLAUDE.md`, `.claude/agents/local-reader.md`
- **Acceptance Criteria:**
  - All 7 `local_*` tools registered and executable via MCP `tools/call`.
  - Path access restricted to project root; `.env`, `.pem`, `.key`, `secrets.env`, `.git/` denied.
  - Returns result + `local_tokens` and `estimated_cloud_tokens_saved`.
- **Test Command:** `go test -count=1 -run 'TestMCPLocalTokenSavingTools' ./...`

## T-AG-1 — Real Anthropic Messages adapter
- **Goal:** Implement `/anthropic/v1/messages`, `anthropic.*` `/v1/messages`, `/anthropic/v1/models`, and `/anthropic/v1/messages/count_tokens` translating to `resolveInferenceTarget` (NPU + `hf.co/` Ollama).
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-1`
- **Files:** `go-bridge/anthropic_adapter.go`, `go-bridge/main.go`, `go-bridge/domains.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Unbuffered SSE stream (`message_start`, `content_block_start/delta/stop`, `message_delta`, `message_stop`, `ping`) and non-streaming JSON.
  - Supports `system` arrays, `tool_use`/`tool_result`, `stop_sequences`, `cache_control` ignore, context guard, and Anthropic error shape with `retry-after`.
- **Test Command:** `go test -count=1 -run 'TestAnthropicMessagesAdapter' ./...`

## T-AG-2 — Mode A launcher profile (`claude-tiiny`)
- **Goal:** Update `/router/client-config?client=claude` to emit Mode A settings (`~/.claude/tiiny.json` / `claude-tiiny` env) with `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN` placeholder, model aliases, and kill switches, clearly marked unsupported by Anthropic.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-2`
- **Files:** `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Emits valid JSON settings and launcher command with no inline secret.
  - Includes kill switches (`CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `DISABLE_PROMPT_CACHING`, `CLAUDE_CODE_ATTRIBUTION_HEADER`).
- **Test Command:** `go test -count=1 -run 'TestRouterClientConfig' ./...`

## T-AG-5 — Other agentic program profiles
- **Goal:** Add/update `/router/client-config` profiles for `codex`, `opencode`, `aider`, `cline`, `continue`, `zed`, `copilot`, `goose`, and `gemini-cli`/`cursor` (MCP-only note) with scoped token placeholders.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-5`
- **Files:** `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - All agent profiles return 200 with valid config and no inline secret.
- **Test Command:** `go test -count=1 -run 'TestAgentClientConfigProfiles' ./...`

## T-AG-6 — API keys separation & short-lived tokens
- **Goal:** Accept both `Authorization: Bearer` and `x-api-key` for bridge client keys, add `tiiny-bridge cli token --ttl 1h` (and `/router/tokens/ephemeral`) for `apiKeyHelper`, and keep upstream cloud keys strictly in `secrets.env`/`0600` state.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-6`
- **Files:** `go-bridge/auth.go`, `go-bridge/main.go`, `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `x-api-key` and `Bearer` both authenticate scoped client tokens.
  - Short-lived token issuance works and expires after TTL.
- **Test Command:** `go test -count=1 -run 'TestAPIKeySeparationAndEphemeralToken' ./...`

## T-AG-7 — Savings view & coding-agent test suite
- **Goal:** Track local vs cloud tokens and estimated cost avoided in `/stats`, add weekly Telegram digest line, and add a `coding-agent` suite to `modeltest.go`.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-7`
- **Files:** `go-bridge/tokens.go`, `go-bridge/modeltest.go`, `go-bridge/telegram_ext.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `/stats` exposes `local_tokens`, `cloud_tokens`, `estimated_cloud_cost_saved_usd`.
  - `modeltest.go` includes `coding-agent` suite.
- **Test Command:** `go test -count=1 -run 'TestTokenSavingsAndCodingAgentSuite' ./...`

## T-AG-3 — Hybrid router (local + Anthropic API key passthrough)
- **Goal:** Route `claude-*` models on `/anthropic/v1/messages` to `https://api.anthropic.com` using `ANTHROPIC_UPSTREAM_API_KEY` only (never proxy claude.ai OAuth tokens), enforce `cloud` token permission and daily cloud budget, and list both local and cloud models in `/anthropic/v1/models`.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-3`
- **Files:** `go-bridge/anthropic_adapter.go`, `go-bridge/auth.go`, `go-bridge/webui.html`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Rejects client `claude.ai` OAuth/session tokens (`sk-ant-oat*`); injects `ANTHROPIC_UPSTREAM_API_KEY` only.
  - Enforces `cloud: true` token flag and daily cloud token budget.
  - Labelled "unsupported by Anthropic" in WebUI and docs.
- **Test Command:** `go test -count=1 -run 'TestHybridAnthropicRouter' ./...`

## T-AG-8 — Agent setup docs, skills & safety notes
- **Goal:** Create `go-bridge/agents-setup.md`, update `skills/tiiny-client-setup` and `skills/tiiny-token-budget` (or add `skills/`), and document the "unsupported by Anthropic" warning for gateway modes.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#T-AG-8`
- **Files:** `go-bridge/agents-setup.md`, `skills/`, `README.md`, `CHANGELOG.md`
- **Acceptance Criteria:**
  - Copy-paste profiles for all tools, mode table, and explicit unsupported-by-Anthropic warning.
- **Test Command:** `sh scripts/verify.sh`
