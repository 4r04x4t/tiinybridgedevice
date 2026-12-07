# MCP (Model Context Protocol) Setup for Antigravity & Coding Agents

`tiiny-bridge` includes a zero-dependency **MCP JSON-RPC 2.0** server in both **HTTP (`POST /mcp`)** and **stdio (`--mcp-stdio`)** modes so tools like **Antigravity**, Cursor, Claude Desktop, or Cline can inspect Tiiny health/stats, manage models, and delegate prompts to the local Tiiny model.

---

## Exposed MCP Tools
- `tiiny_health` — bridge health, active USB/Wi-Fi transport, Tailscale IP, and Model Watchdog status
- `tiiny_stats` — cumulative token usage (`prompt_tokens`, `completion_tokens`, `total_tokens`)
- `tiiny_list_models` — list models on the connected Tiiny device
- `tiiny_model_control` — `start`, `stop`, or `interrupt_all` models on the Tiiny NPU
- `tiiny_chat` — send a coding or reasoning prompt to the local Tiiny model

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

