# MCP (Model Context Protocol) Setup for Antigravity & Coding Agents

`tiiny-bridge` includes a zero-dependency **MCP JSON-RPC 2.0** server in both **HTTP (`POST /mcp`)** and **stdio (`--mcp-stdio`)** modes so tools like **Antigravity**, Cursor, Claude Desktop, or Cline can inspect Tiiny health/stats, manage models, and delegate prompts to the local Tiiny model.

---

## Exposed MCP Tools

`tools/list` returns 24 tools. On the HTTP endpoint (`POST /mcp`) the token decides which of them may be called (`mcpClientAllowedTools` and `mcpToolNeedsAdmin` in `go-bridge/mcp.go`); a tool that is not on the client list, including a name the bridge does not know, needs the admin bridge token.

### Any client token
- `tiiny_health` — bridge health, active USB/Wi-Fi transport, Tailscale IP, and Model Watchdog status
- `tiiny_stats` — cumulative token usage (`prompt_tokens`, `completion_tokens`, `total_tokens`)
- `tiiny_list_models` — list models on the connected Tiiny device
- `tiiny_npu_status` — live NPU, CPU and memory usage and the running models
- `tiiny_sys_status` — Tiiny OS system status (CPU, GPU, NPU utilization, memory, AC power mode)
- `tiiny_vault_query` — search documents and memories in the Tiiny Vault
- `tiiny_webapp_control` with `action` `list` or `running` — list the device's web apps
- `job_status`, `job_result` — status and result of a durable agent job; a client sees only its own jobs

### Admin token only
- `route_set` — set the `local`, `cloud` or `auto` route of one client
- `tiiny_model_control` — `start`, `stop`, or `interrupt_all` models on the Tiiny NPU
- `tiiny_chat` — send a coding or reasoning prompt to the local Tiiny model
- `tiiny_generate_image` — generate an image (`/v1/images/generations`)
- `tiiny_tts` — synthesize speech (`/v1/audio/speech`)
- `tiiny_model_test` — run a model test suite (`smoke`, `multilingual`, `coding`, `coding-agent`, `reasoning`)
- `tiiny_webapp_control` with `action` `start` or `stop`
- `agent_run` — run a named bridge agent (default `web`) with a task
- `local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm` — hand reading, searching, digesting and drafting to the local model to save cloud tokens
- `local_agent_task` — run a complete task on the local model with read-only PC tools

### Where the `local_*` file tools read
The `local_*` tools that read files (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_extract`, and `local_log_digest` / `local_draft` when given paths) are limited to one project root and never read credential files.
- **On the bridge (`POST /mcp`, agent runs):** they are refused unless `TIINY_MCP_ROOT` is set on the bridge to the directory they may read. `/` is never accepted.
- **Over stdio (`--mcp-stdio`) on your PC:** the root is `TIINY_MCP_ROOT` when set, otherwise the directory the client started the bridge binary in.

---

## Option 1: Stdio MCP (Recommended for Antigravity / Local Clients)

Point your client's `mcpServers` config to the local `tiiny-bridge` binary, forwarding to your router over LAN, WireGuard, or Tailscale:

```json
{
  "mcpServers": {
    "tiiny": {
      "command": "/path/to/tiiny-bridge",
      "args": [
        "--mcp-stdio",
        "--mcp-url", "http://192.168.1.250:11435"
      ],
      "env": {
        "BRIDGE_AUTH_TOKEN": "<optional-bridge-token>"
      }
    }
  }
}
```
*(Or omit `--mcp-url` and pass `--device-ip 172.29.41.121` directly if Tiiny is plugged into the same machine.)*

---

## Option 2: HTTP MCP (`POST /mcp`)

For MCP clients supporting HTTP JSON-RPC endpoints, point directly to:
- **URL:** `http://<bridge-host>:11435/mcp`
- **Auth header (if `--bridge-token` is set):** `Authorization: Bearer <BRIDGE_AUTH_TOKEN>`
- A client token (`BRIDGE_CLIENT_TOKENS`) works too, for the tools listed under "Any client token".

---

## When to Use MCP vs. Model Provider Endpoints
- **Use MCP (`/mcp` or `--mcp-stdio`)** when an IDE or agent (such as **Antigravity**, Cursor, or Claude Desktop) wants to call Tiiny **as a tool** (for example `tiiny_chat`, `tiiny_list_models`, `local_summarize_file`; see the lists above).
- **Use OpenAI / Anthropic / Ollama endpoints** (`http://<bridge-host>:11435/v1`, `/anthropic`, `/ollama`) when a coding CLI or harness (such as Codex CLI, OpenCode, Cline, or KiloCode) uses the local Tiiny model **as its primary LLM provider**.

