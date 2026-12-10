---
name: tiiny-client-setup
description: Exact copy-paste configurations to connect OpenAI Codex CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, and community Tiiny apps (tiiny-remote, tiiny-control-panel, tiinyos-linux) to tiiny-bridge. Use when pointing a coding CLI, SDK, harness or Tiiny app at the bridge, choosing the bridge host (local, LAN, WireGuard, Tailscale), or when a client gets connection, model ID (404) or token errors against the bridge.
---

# Tiiny Client & Harness Setup (Step-by-Step)

Replace `<BRIDGE_HOST>` with:
- `127.0.0.1` (local)
- `192.168.1.250` (secondary router on LAN)
- `10.66.66.1` (WireGuard)
- `tiiny-router` (Tailscale MagicDNS)

---

## 1. OpenAI Codex CLI (Fixes `-32600 modelProviderNotConfigured`)
Why it fails without this: Codex TUI `model/list` requires an explicit `[model_providers.<id>]` block in `~/.codex/config.toml`; setting `OPENAI_BASE_URL` alone triggers `modelProviderNotConfigured`.

Copy `codex-config.example.toml` into `~/.codex/config.toml`:
```toml
model = "Qwen/Qwen3-Coder-Next"
model_provider = "tiiny_bridge"

[model_providers.tiiny_bridge]
name = "Tiiny Local Bridge"
base_url = "http://<BRIDGE_HOST>:11435/v1"
env_key = "TIINY_API_KEY"
wire_api = "responses"
request_max_retries = 2
stream_max_retries = 2
stream_idle_timeout_ms = 240000
```
Verify:
```sh
export TIINY_API_KEY="<your_token_or_bridge_token>"
codex exec -m Qwen/Qwen3-Coder-Next "Reply with OK"
codex
```

---

## 2. DeepSeek / OpenAI-Compatible Harnesses
```sh
export OPENAI_BASE_URL="http://<BRIDGE_HOST>:11435/v1"
export OPENAI_API_KEY="<your_token_or_bridge_token>"
```
Important: Always set the harness model name to an **actually loaded Tiiny model ID** (check `curl http://<BRIDGE_HOST>:11435/v1/models`). Sending `"deepseek-chat"` or `"gpt-4o"` returns `404` unless that exact ID exists on Tiiny.

---

## 3. Anthropic-Compatible Harnesses (e.g. Claude Code)
> **Note:** Anthropic states that routing Claude Code to non-Claude models via `ANTHROPIC_BASE_URL` is **unsupported by Anthropic**. Prefer **MCP delegation** (`local_*` tools in `--mcp-stdio`) whenever possible, and **never** proxy `claude.ai` subscription OAuth tokens (`sk-ant-oat*`).

For Mode A (`~/.claude/tiiny.json`), fetch `/router/client-config?client=claude&format=raw` and launch `claude --settings ~/.claude/tiiny.json` with `ANTHROPIC_AUTH_TOKEN` set to a scoped bridge token (or `tiiny-bridge cli token --ttl 1h`). See `go-bridge/agents-setup.md` for Codex `[profiles.tiiny]`, OpenCode, Aider, Cline, Continue, Zed, Copilot, Goose, and Cursor profiles.

### Claude Tiiny Local Hook
For zero-cloud-token prompt interception in one project:
```sh
export TIINY_API_KEY="<bridge-admin-token>"
tiiny-bridge --cli local-install
tiiny-bridge --cli local on --for 2h
```
The hook is silent while disabled. It returns a `UserPromptSubmit` block decision while enabled, and can be turned off with `tiiny-bridge --cli local off`. It is a read-only local-agent path: changes are proposed under `.tiiny/patches/`, not applied automatically.

---

## 4. Ollama-Compatible Clients
```sh
export OLLAMA_HOST="http://<BRIDGE_HOST>:11435/ollama"
```

---

## 5. Community Tiiny Apps & TiinyOS Desktop (`tiinyos-linux`, `tiiny-remote`, `tiiny-control-panel`)
- **For `tiinyos-linux` / TiinyOS Desktop over LAN or Direct PC-to-Router Ethernet:**
  Enable `TIINYOS_COMPAT="true"` (`--tiinyos-compat`) on `tiiny-bridge` (make sure `uhttpd` is stopped so port `80` is free, and set `TIINY_DEVICE_IP="172.29.41.121"`). The bridge relays UDP `39217` discovery, TCP `39218 /device.json` (rewriting IP metadata to the router IP), TCP `80` virtual hosts + WebSockets, and TCP `5555` upgrades. Optionally run `sudo ./scripts/setup-direct-lan-pc.sh --router-ip 192.168.1.250 --tiinyos-hosts --apply-hosts`.
- **Over WireGuard (L3 VPN):** Add forwarding between `wg0` and `usb0` on the router, and add the Tiiny USB subnet (e.g. `172.29.41.0/24`) to client `AllowedIPs`.
- **Over Tailscale (L3 VPN):** Run `tailscale up --hostname=tiiny-router --advertise-routes=172.29.41.0/24 --accept-dns=false` and approve the route in the Tailscale admin console.

---

## 6. MCP Clients (Antigravity, Cursor, Claude Desktop)
Use MCP when your AI coding tool wants to invoke Tiiny **as an MCP tool**, rather than replacing its primary LLM provider:
- **Any client token:** `tiiny_health`, `tiiny_stats`, `tiiny_list_models`, `tiiny_npu_status`, `tiiny_sys_status`, `tiiny_vault_query`, `job_status`, `job_result`, and `tiiny_webapp_control` with `list` or `running`.
- **Admin token only:** `route_set`, `tiiny_model_control`, `tiiny_chat`, `tiiny_generate_image`, `tiiny_tts`, `tiiny_model_test`, `agent_run`, `tiiny_hf_pull`, `tiiny_hf_delete`, `tiiny_hf_ps`, `tiiny_hf_load`, `tiiny_hf_unload`, `tiiny_memory`, `tiiny_webapp_control` with `start` or `stop`, and the `local_*` tools (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm`, `local_agent_task`).
- **`local_*` file tools:** on the bridge they need `TIINY_MCP_ROOT` set to the directory they may read; over `--mcp-stdio` they read `TIINY_MCP_ROOT` when set, else the directory the binary was started in.
- **Stdio (`--mcp-stdio`):** Run `/path/to/tiiny-bridge --mcp-stdio --mcp-url http://<BRIDGE_HOST>:11435` (or `--device-ip 172.29.41.121` for direct USB).
- **HTTP (`POST /mcp`):** Point to `http://<BRIDGE_HOST>:11435/mcp` (with `Authorization: Bearer <BRIDGE_AUTH_TOKEN>` if enabled).
See [go-bridge/mcp-setup.md](../../go-bridge/mcp-setup.md) for copy-pasteable `mcpServers` JSON.
