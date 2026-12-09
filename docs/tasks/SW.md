# Task Cards: Part Y (SW-1..SW-5) — Switch Main Model Off for Every Agent Tool

## SW-2 — Codex CLI profiles & setup
- **Goal:** Support `/router/client-config?client=codex&mode=profile|default` generating `[profiles.tiiny]` and `[profiles.tiiny-fast]` (plus `codex-local`/`codex-cloud` aliases), add `tiiny-bridge cli codex-setup` merging into `~/.codex/config.toml` with backup, and verify `/v1/responses` SSE (`response.output_text.delta`, tool calls, `response.completed`) with regression test.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#SW-2`
- **Files:** `go-bridge/router_admin.go`, `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `mode=profile` preserves existing default provider while adding `[profiles.tiiny]` and `[profiles.tiiny-fast]`.
  - `cli codex-setup` creates a `.bak` backup before merging.
- **Test Command:** `go test -count=1 -run 'TestCodexSwitchProfilesAndSetup' ./...`

## SW-1 — Bridge-side `route_mode` per client
- **Goal:** Add per-token `route_mode: local|cloud|auto` with `--for` auto-revert timer, data-driven per-tool model alias table, `X-Tiiny-Served-By: local:<model>` / `cloud:<provider>`, OpenAI + Anthropic cloud passthrough with `OPENAI_UPSTREAM_API_KEY` / `ANTHROPIC_UPSTREAM_API_KEY` (never proxy ChatGPT or claude.ai subscription OAuth), `/router/route`, Telegram `/route`, MCP `route_set`, and WebUI toggle.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#SW-1`
- **Files:** `go-bridge/route_mode.go`, `go-bridge/main.go`, `go-bridge/anthropic_adapter.go`, `go-bridge/mcp.go`, `go-bridge/telegram_ext.go`, `go-bridge/cli.go`, `go-bridge/webui.html`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - `local` never sends data out and maps aliases (`gpt-*` -> local); `cloud` requires `cloud=true` + API key; `--for` reverts automatically.
- **Test Command:** `go test -count=1 -run 'TestBridgeRouteModeAndAutoRevert' ./...`

## SW-4 — One switch command (`tiiny-bridge cli use`)
- **Goal:** Implement `tiiny-bridge cli use local|cloud|auto [--tools ...] [--for 2h]` flipping `route_mode` on the bridge (or client-side config backups when offline/standalone) and printing exact changes + undo instructions.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#SW-4`
- **Files:** `go-bridge/cli.go`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Calls `/router/route` for matching client tokens and prints clear change summary + undo command.
- **Test Command:** `go test -count=1 -run 'TestCLIUseSwitchCommand' ./...`

## SW-3 — Other tools profiles & verified notes
- **Goal:** Refine `/router/client-config` and `go-bridge/agents-setup.md` for OpenCode, Aider, Cline/Roo, Continue, Zed, Goose (`GOOSE_PROVIDER`/`GOOSE_MODEL`), Gemini CLI (MCP / custom endpoint verified), Cursor (OpenAI base URL override / MCP verified), and VS Code Copilot BYOK (Ollama/OpenAI verified).
- **Source:** `EXTENSION-PROPOSAL-VISION.md#SW-3`
- **Files:** `go-bridge/router_admin.go`, `go-bridge/agents-setup.md`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - All tool profiles valid; verified `*verify*` notes documented.
- **Test Command:** `go test -count=1 -run 'TestAgentClientConfigProfiles' ./...`

## SW-5 — Safety, data-driven aliases & quality guard
- **Goal:** Ensure `route_mode=local` enforces `X-EGRESS=local`, per-tool model alias table is data-driven (`/router/route/aliases` + JSON config), `auto` checks `coding-agent` quality pass status, and `go-bridge/agents-setup.md` includes "Switching the main model" with supported vs unsupported notes.
- **Source:** `EXTENSION-PROPOSAL-VISION.md#SW-5`
- **Files:** `go-bridge/route_mode.go`, `go-bridge/agents-setup.md`, `go-bridge/main_test.go`
- **Acceptance Criteria:**
  - Alias table editable via `/router/route/aliases`; `local` enforces `X-EGRESS=local`; docs updated.
- **Test Command:** `go test -count=1 -run 'TestSwitchSafetyAndAliases' ./...`
