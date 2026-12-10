# MCP (Model Context Protocol) Setup for Antigravity & Coding Agents

`tiiny-bridge` includes a zero-dependency **MCP JSON-RPC 2.0** server in both **HTTP (`POST /mcp`)** and **stdio (`--mcp-stdio`)** modes so tools like **Antigravity**, Cursor, Claude Desktop, or Cline can inspect Tiiny health/stats, manage models, and delegate prompts to the local Tiiny model.

---

## Exposed MCP Tools

`tools/list` returns 30 tools. On the HTTP endpoint (`POST /mcp`) the token decides which of them may be called (`mcpClientAllowedTools` and `mcpToolNeedsAdmin` in `go-bridge/mcp.go`); a tool that is not on the client list, including a name the bridge does not know, needs the admin bridge token.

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
- `tiiny_hf_pull` — pull a single-file GGUF model `hf.co/<owner>/<repo>[:<quant>]` onto the Tiiny (`POST /router/hf/ollama/pull`)
- `tiiny_hf_delete` — delete a pulled `hf.co/...` model (`DELETE /router/hf/ollama/delete`)
- `tiiny_hf_ps` — list the `hf.co/...` models loaded in the Tiiny's RAM, with size and expiry (`GET /router/hf/ollama/ps`; read-only, but admin because it may start OpenWebUI)
- `tiiny_hf_load` — load an `hf.co/...` model into RAM and keep it there (`keep_alive`, default `30m`) before a chat (`POST /router/hf/ollama/load`)
- `tiiny_hf_unload` — unload an `hf.co/...` model to free RAM (`POST /router/hf/ollama/unload`); `all: true` unloads every loaded Ollama model
- `tiiny_memory` — memory overview for hf.co models (`GET /router/hf/memory`): Tiiny RAM, loaded Ollama models, running NPU models and web apps, and what `--hf-make-room` could free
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

### Always-fresh MCP config

The bridge may run on the router (`http://192.168.1.1:11435`), on this PC (`tiiny-bridge --device-ip <tiiny-ip>`, `http://127.0.0.1:11435`) or behind WireGuard / Tailscale. `mcp-sync` (PC only) finds the one that answers now and points Claude Code's `tiiny` MCP server at it:

```sh
# once: keep the token in a private file (router: read it over ssh)
mkdir -p ~/.config/tiiny-bridge
ssh root@192.168.1.1 "sed -n 's/^BRIDGE_AUTH_TOKEN=\"\{0,1\}\([^\"]*\)\"\{0,1\}$/\1/p' /etc/tiiny-bridge/secrets.env" > ~/.config/tiiny-bridge/token
chmod 600 ~/.config/tiiny-bridge/token

tiiny-bridge cli mcp-sync                 # find the bridge, update Claude Code if needed
tiiny-bridge cli mcp-sync --install-hook  # re-check at every new Claude Code session
```

Probe order (each candidate about 1.5 s, all in parallel; the first working one in this order wins): `--url` or `TIINY_BRIDGE_URL`; `127.0.0.1:11435` (this PC); `tiiny-bridge.local:11435` (mDNS) and `192.168.1.1:11435` (router); the last working URL in `~/.config/tiiny-bridge/mcp-sync.json`; the `extra_candidates` list in that file, for VPN addresses, e.g. `{"extra_candidates": ["http://100.64.0.7:11435", "http://10.8.0.1:11435"]}`. A candidate counts only when `GET /health` answers as a tiiny-bridge and an MCP `initialize` with the token succeeds.

Token: `BRIDGE_AUTH_TOKEN`, `--token-file`, else `~/.config/tiiny-bridge/token` (refused when group or others can read it). That file is the default token of every `tiiny-bridge --cli` command, not only `mcp-sync`. It is never printed; `mcp-sync.json` keeps only its SHA-256.

- Claude Code is changed (`claude mcp remove tiiny -s <scope>` then `claude mcp add --transport http --scope <scope> tiiny <url>/mcp --header "Authorization: Bearer ..."`) only when the URL, token or scope changed; `--force` re-adds anyway. `--scope user` (default, so every project gets it), `project` or `local`. A `tiiny` entry in another scope for the current directory (`.mcp.json`, or the project block of `~/.claude.json`) would shadow the user one, so it is removed. The entry is also re-added when it is missing from `~/.claude.json`.
- `--print` prints the JSON config for other clients (token shown as `***` unless `--show-token`); `--client cursor|claude-desktop|vscode|...` prints the bridge's `/router/client-config` output for that client, built from the address you reached it at.
- `--install-hook` adds a `SessionStart` hook to `~/.claude/settings.json` (other hooks are kept; running it twice adds one hook) that runs `tiiny-bridge --cli mcp-sync --quiet || true` with a 10 s timeout, so a missing bridge never blocks a session. `--uninstall-hook` removes it. When the address changed, the session that ran the hook may still hold the old one; the next session (or `/mcp` reconnect) uses the new one.
- Exit codes: 0 found (and Claude Code up to date), 1 no bridge reachable (the tried URLs and reasons are listed) or Claude Code could not be updated, 2 usage error.

---

## External MCP servers

The bridge can re-export tools of other MCP servers (Streamable HTTP only) as `ext_<server>__<tool>`, for example the PC runner's `ext_pc__cmd_go_test` ([docs/pc-runner.md](../docs/pc-runner.md)). It is off by default; the rules are in [SPEC.md section 3.3](../SPEC.md#33-external-mcp-servers-tiiny_ext_mcp).

1. Switch it on in the init script or the systemd environment file and restart: `TIINY_EXT_MCP=lan` (only servers on a literal LAN address), `public` (only `https` servers on the internet) or `all`. The bridge must have an admin token (`BRIDGE_AUTH_TOKEN`); without one it refuses to start with external MCP on.
2. Add a server from a LAN machine with the admin token. Put the server's token into a file (mode 0600) or pipe it in; it is never taken from the command line. A `--token-file` after the command name is the server's token; one before it (`--cli --token-file`) is the bridge admin token:

   ```sh
   BRIDGE_AUTH_TOKEN=... tiiny-bridge --cli --url http://<bridge-host>:11435 \
     ext-mcp-add pc http://192.168.1.50:9895/mcp --network lan --timeout 360 --token-file ~/.config/tiiny-bridge/runner.token
   ```

   The reply lists every offered tool with its `sha256` (and `runner_safe` when the server marks it read-only). Nothing is pinned yet.
3. Pin the tools you want, in the same step with `--pin-all` or `--pin cmd_git_status:noapprove,cmd_go_test`, or later with `ext-mcp-pin pc cmd_git_status:<sha256>:noapprove`. `--timeout` is the limit for one call in seconds (5 to 660, default 30); for the PC runner give it the longest command plus 60 s for its terminal approval. `:noapprove` lets an agent's durable job use the tool without an admin approval; it changes nothing else.
4. `ext-mcp-list` shows the servers and their state, `ext-mcp-refresh pc` fetches the offered tools again (a tool whose definition changed stays unusable until you pin it again), `ext-mcp-rm pc` removes the server and its token. The same actions are `GET`, `POST` and `DELETE` on `/router/ext-mcp`.

Claude Code and other MCP clients then see the pinned tools through the bridge, for example with `tiiny-bridge --mcp-stdio --mcp-url http://<bridge-host>:11435` and the admin token in `BRIDGE_AUTH_TOKEN`. Only an admin caller sees or calls `ext_` tools; client and ephemeral tokens get `permission_error`. Every `ext_` tool is marked `destructiveHint: true`, so a client that asks before such tools asks every time. The `tools/list` count above does not include them.

- **Plain http:** a `lan` server may use `http`. Then the token and all traffic are readable by anyone on that LAN; the add reply carries a `warning`. Use it only on a network you trust.
- **Untrusted output:** what an external tool returns is data from another machine. The bridge wraps it as `<tool_output trust="untrusted_data">` and caps it at 32 KiB, but a model can still be misled by text in it (prompt injection). Pin only servers you control, and keep `noapprove` for read-only commands.
- **Agents:** an agent may use an `ext_` tool only when its `tools` list names it exactly. See SPEC.md section 3.3 for approvals, egress and the audit records.

---

## When to Use MCP vs. Model Provider Endpoints
- **Use MCP (`/mcp` or `--mcp-stdio`)** when an IDE or agent (such as **Antigravity**, Cursor, or Claude Desktop) wants to call Tiiny **as a tool** (for example `tiiny_chat`, `tiiny_list_models`, `local_summarize_file`; see the lists above).
- **Use OpenAI / Anthropic / Ollama endpoints** (`http://<bridge-host>:11435/v1`, `/anthropic`, `/ollama`) when a coding CLI or harness (such as Codex CLI, OpenCode, Cline, or KiloCode) uses the local Tiiny model **as its primary LLM provider**.

