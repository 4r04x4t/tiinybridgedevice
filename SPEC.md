# Tiiny Local Bridge — Technical Specification

## 1. Overview and Goals
**Tiiny Local Bridge (`tiiny-bridge`)** is a lightweight, zero-dependency **Go** local adapter and network gateway that unifies communication between Tiiny AI Pocket Lab endpoints and external clients (OpenAI Codex CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, `tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`, and Telegram).

The primary deployment target is a **stripped-down OpenWrt router** that:
- Connects to the Tiiny device over **USB-C and/or Wi-Fi**,
- Operates **without a DHCP server** as a secondary device plugged into a main router's LAN (dumb AP / USB-to-LAN appliance),
- Exposes secure remote access via **WireGuard split-tunnel**, **Tailscale** (no port-forwarding required), and a built-in **Telegram Bot**,
- Runs a **Model Pinning Watchdog** to keep a chosen model loaded on Tiiny with automatic forced recovery (`unload_all` → `start`),
- Enforces **token usage tracking and context/output guardrails** (`--max-output-tokens`, `--max-context-chars`, `/stats`).
- Provides per-client `local`, `cloud`, and `auto` routing with scopes, quotas, daily cloud budgets, aliases, and deterministic expiry.

Canonical flag and environment-variable names are maintained in one table: [docs/CONFIGURATION.md](docs/CONFIGURATION.md).

---

## 2. Identified Tiiny Protocol & Schema Gaps (`dev.tiiny.ai`)

| Area | Observed / Documented Gap | Bridge Solution |
|---|---|---|
| **Codex TUI `model/list`** | `modelProviderNotConfigured` (`-32600`), while `codex exec` starts with fallback metadata warnings | Explicit `[model_providers.tiiny_bridge]` config + normalized `/v1/models` |
| **`/v1/responses`** | `dev.tiiny.ai` documents `/v1/chat/completions` only, not `/v1/responses` | `translate` mode: `/v1/responses` ↔ `/v1/chat/completions` + SSE event translation |
| **`/v1/models` schema** | Tiiny SDK docs explicitly note `models()` is incompatible with device `/v1/models` | Strict OpenAI `{"object":"list","data":[...]}` normalization |
| **Gateway errors (`401`)** | Flat JSON (`{"error":"unauthorized","reason":...}`) instead of nested object | Normalized OpenAI `{"error":{"message","type","code"}}` format |
| **Virtual `Host:` routing** | Multiple subsystems share one IP via `Host:` headers (`openai.api.tiiny`, `auth.api.tiiny.local`, `wifi.api.tiiny`, `kb.tiiny.local`, `connector.api.tiiny`) | Automatic `Host:` injection via `--device-ip` / `--wifi-ip` without `/etc/hosts` hacks |
| **240s NPU timeout & `529`** | Long inference / SSE streams can hit timeouts; model loading returns `529` + `Retry-After` | No global `Client.Timeout`; `ResponseHeaderTimeout: 240s`, SSE `Flusher`, transparent `529` retry |
| **Over-context `500`** | Tiiny returns HTTP `500` when input exceeds the model context window | Optional `--max-context-chars` message trimming & `--max-output-tokens` cap |

---

## 3. System Architecture & Transport

### 3.1. Dual Link to Tiiny (USB + Wi-Fi Failover)
- **Primary link (`--device-ip` / `TIINY_DEVICE_IP`)**: USB-C network interface (`usb0`, RNDIS / CDC-ECM). *(Note: USB provides local device-to-host networking only; per `dev.tiiny.ai`, Tiiny requires its own Wi-Fi connection for model downloads, Connectors, and system updates.)*
- **Secondary / alternative link (`--wifi-ip` / `TIINY_WIFI_IP`)**: Wi-Fi link (when the router reaches Tiiny over Wi-Fi STA or shared LAN).
- **Automatic health-aware failover**: the bridge probes both endpoints (`/v1/models`, 2s timeout). When USB is reachable it is active (`active_transport: "usb"`); if USB drops, traffic fails over to Wi-Fi (`"wifi"`).
- **Web browsing in USB-only mode**: because `--web-tools` (`web_search` / `web_fetch`) and the Telegram Bot use the **router's own wired internet connection**, models on Tiiny can search the live web even when Tiiny's Wi-Fi is disabled.

### 3.2. Unified Routes (Single Port `:11435`)

Authentication classes (decided in `go-bridge/main.go` and `go-bridge/http_dispatch.go`):
- **public**: answered without a bridge token.
- **client**: needs a bridge token of any kind (admin, client or ephemeral) once a bridge, client or kiosk token is configured; without any configured token the bridge runs open.
- **admin**: needs the admin bridge token, and the request must come from loopback, a private or link-local address, or the `100.64.0.0/10` range that Tailscale uses. Client, kiosk and ephemeral tokens are refused. This covers `/router/*` (except `/router/about`), the device's system paths (`/api/v1/sys/*`, on every route that forwards to the device and in every spelling, and its firmware upgrade port `5555`) and every path that contains `/unload_all`.
- **kiosk read-only**: the kiosk token (`BRIDGE_KIOSK_TOKEN`) is accepted for `GET` and `HEAD` on exactly the paths listed in the Kiosk column (a sub-path is allowed only when it is listed) and refused everywhere else.

| Route | Auth | Kiosk | Target / purpose |
|---|---|---|---|
| `/`, `/ui` | public | yes | Embedded WebUI; `/cgi-bin/luci*` redirects to `/` |
| `/manifest.json`, `/sw.js` | public | no | Web app manifest and service worker script |
| `/i18n`, `/i18n/<lang>.json` | public | no | Language list and message catalogue |
| `/health` | public | yes | Active transport, component health, watchdog status |
| `/stats`, `/stats/history`, `/metrics` | client (any bridge token; open when no token is configured; not counted toward `rpm=`/`tpd=` quotas) | yes | Token usage and request counts; hourly and daily usage history (section 5); Prometheus metrics |
| `/router/about` | public | yes | Project information and donation addresses |
| `POST /telegram/webhook` | public (checked against the Telegram webhook secret header) | no | Telegram updates in webhook mode |
| `/v1/*` | client | `GET /v1/models` | OpenAI API on `openai.api.tiiny`: `/v1/models` (device and `hf.co/` models), `/v1/models/<id>`, `/v1/chat/completions`, `/v1/responses` adapter, `/v1/embeddings`, `/v1/files`, `/v1/audio/*`, `/v1/images/generations`, `/v1/rerank`, `/v1/fim/completions` |
| `POST /v1/batch`, `GET /v1/batch/<id>` | client | no | JSONL batch; items run with the caller's token |
| `/anthropic/*` | client | no | Anthropic Messages adapter (`/v1/messages`, `/v1/messages/count_tokens`, `/v1/models`) |
| `/ollama/*` | client | no | Ollama API on `ollama.api.tiiny` (`/api/chat`) |
| `POST /mcp` | client; most tools need the admin token (see [mcp-setup.md](go-bridge/mcp-setup.md)) | no | MCP JSON-RPC server |
| `/.well-known/agent.json`, `/a2a/tasks` | client | no | Agent card and agent tasks |
| `/api/v1/*` | client; `/api/v1/sys/*` and `unload_all`: admin | `GET` on `/api/v1/models`, `/api/v1/models/running`, `/api/v1/npu/status`, `/api/v1/sys/status`, `/api/v1/sys/storage`, `/api/v1/sys/storage/{llm,agent}`, `/api/v1/sys/performance`, `/api/v1/sys/ac_power/` | Device control plane on the active device IP: models (`download`, `start`, `stop`, `interrupt_all`), NPU status, tasks, web apps |
| `/api/v1/models/import*` | client | no | Native HuggingFace importer on `api.tiiny` |
| `POST /manage/auth/login` | client | no | Logs the bridge in to the device, captures the device token and unlocks the data disk; the reply has `data_state` |
| `/manage/auth/*` | client; `sys/*` paths: admin | no | `auth.api.tiiny.local` (`/api/v1/...`): activation, registration, account management |
| `/manage/wifi/*` | client; `sys/*` paths: admin | no | `wifi.api.tiiny` (`/api/v1/...`): Tiiny Wi-Fi status, scan, connect |
| `/manage/vault/*` | client | `GET` on `kb/sources/files`, `kb/query` | `kb.tiiny.local`: Vault files, semantic search, profile |
| `/manage/connector/*` | client | no | `connector.api.tiiny`: connectors and custom MCP configuration |
| `/manage/agents/*`, `/manage/p8800/*` | client | no | `agents.api.tiiny`, `p8800.api.tiiny` |
| `/device.json` | client | yes | `<active-ip>:39218` device discovery metadata |
| `/webapp/<port>/*` | client; device system paths and port `5555`: admin | no | Web apps running on the device; the OpenWebUI port (`9891`) is refused with `403` |
| `/router/info`, `/router/selftest`, `/router/time`, `/router/token`, `/router/transport` | admin | `/router/info` | Router information, self-test, clock, device token, active transport |
| `/router/settings`, `/router/autostart`, `/router/devices`, `/router/devices/select` | admin | `/router/settings`, `/router/devices` | Bridge settings, pinned model, device discovery and selection |
| `/router/wifi`, `/router/vpn`, `/router/dyndns` | admin | no | Router Wi-Fi radio, WireGuard, DynDNS |
| `/router/config/export`, `/router/config/import` | admin | no | Configuration backup and restore; import saves settings like `POST /router/settings` (reply `persisted`, `persist_note`) and skips the listen and device addresses (`skipped`) |
| `/router/factory-reset`, `/router/upload-sysupgrade`, `/router/upload-tplink` | admin | no | Factory reset and firmware restore |
| `/router/route`, `/router/route/aliases`, `/router/tokens/ephemeral`, `/router/client-config` | admin | `/router/route` | Per-client route modes (default `local`: nothing leaves the bridge, `claude-*` models are refused unless aliased to a local model), durations and aliases (exact match first, then longest prefix); short-lived tokens; client configuration generator |
| `/router/openwebui-account` | admin | no | OpenWebUI account for hf.co/ models. GET: `email`, `password_set`, `signed_in`, `openwebui_locked`, `last_error` (never the password). POST `{email,password}` saves to secrets.env, applies at once and signs in (`502 openwebui_auth_failed` / `503 openwebui_unavailable` when that fails, still saved); `{"test":true}` signs in fresh; `{"clear":true}` removes both keys |
| `/router/logs`, `/router/logs/level`, `/router/logs/stream`, `/router/logs/report`, `/router/audit` | admin | `/router/logs` | Log ring, log level, live stream, diagnostic report, audit trail (`?class=admin\|denial\|all`): every state-changing admin request (method, path, status or `error panic` when the handler panicked, the checked credential as actor; never a body or query) plus auth lockouts, Telegram admin commands and buttons (command word only) and MCP state tools (tool and action only), and denials in their own ring; each admin record is also one `[audit]` syslog line; with `--audit-persist` (`TIINY_AUDIT_PERSIST=1`, off by default) admin records are also saved to `/etc/tiiny-bridge/state/audit.jsonl` (32 KiB, 30 writes an hour at most plus a final write at shutdown) and read back at start |
| `/router/telegram`, `/router/telegram/command`, `/router/telegram/approvals*` | admin | `/router/telegram` | Telegram bot settings, command forwarding, pending approvals |
| `/router/hf/search`, `/router/hf/files`, `/router/hf/resolve`, `/router/hf/compatible` | admin | no | HuggingFace search, file list and compatibility check |
| `/router/hf/import`, `/router/hf/import/{toolkits,inspect,status,jobs,config,events,residuals}` | admin | no | Aliases of the native importer |
| `/router/hf/ollama/{status,models,pull,delete,chat,pull-url,sharded}` | admin | `status`, `models` | GGUF models on the device's Ollama backend (`pull-url` answers `501`) |
| `/router/hf/ollama/{ps,load,unload}` | admin | `ps` | Ollama model state: `GET ps` lists loaded models (`/api/ps`), `POST load {model, keep_alive?}` loads one (default `30m`, waits up to `--hf-timeout`), `POST unload {model}` frees its RAM. Out of memory: `507 model_too_large_for_memory`. |
| `/router/hf/memory` | admin | — | `GET`: Tiiny RAM (total/used/free from `/api/v1/sys/status`), loaded Ollama models, running NPU models and web apps, the make-room mode and what each mode could free. Changes nothing. |
| `/router/models/library`, `/router/modeltest*` | admin | `/router/models/library` | Model library; model test runs, events and reports |
| `/router/presets`, `/router/webhooks`, `/router/pipelines`, `/router/research*` | admin | no | Prompt presets and outgoing webhooks (both saved across restarts, see docs/CONFIGURATION.md), pipelines, research jobs (web search only for a caller in `auto` or `cloud` route mode without `X-EGRESS: local` and not in `--offline` mode; otherwise it names `web_search` in `tools_unavailable` and asks only the local model, and a `cloud` caller that sends `X-EGRESS: local` gets a failed job instead of a cloud call; the model call follows the caller's route mode; Telegram `/research`, also through `POST /router/telegram/command`, uses the `telegram` client's route mode and keeps an `X-EGRESS: local` that request sent) |
| `/router/agents*` | admin | no | Agent definitions, `<name>/run`, `jobs`, `runs`, `pattern`, `tiiny-native` |
| `/router/local-session/<id>` | admin | no | Bounded sessions of the local-mode hook: at most 8 sessions and 512 KiB for the whole store (least recently used evicted first), 2 h idle expiry; tool results for a session that is gone answer `409 local_session_expired`, a body over the cap `413` |
| `/router/ext-mcp`, `/router/ext-mcp/<name>`, `/router/ext-mcp/<name>/{refresh,pin}` | admin | no | External MCP registry (section 3.3): `GET` lists servers (tokens only as `token_set`), `POST` adds or updates one and can pin tools, `DELETE /<name>` removes one, `POST /<name>/refresh` fetches the offered tools again, `POST /<name>/pin` pins tools by name and sha256. Bodies at most 16 KiB with no unknown fields. `404 ext_mcp_off` while `TIINY_EXT_MCP=off`; provider errors map to `404`, `400`, `507`, `502` and `504` |


### 3.3. External MCP Servers (`TIINY_EXT_MCP`)

The bridge is a small MCP client for admin-registered Streamable HTTP servers and re-exports their pinned tools on its own `/mcp`. It never starts stdio servers and never runs commands.

- **Switch:** `--ext-mcp` / `TIINY_EXT_MCP` = `off` (default), `lan`, `public` or `all` (`1` = `all`). With `off` the registry file is not read, `/router/ext-mcp` answers `404`, no `ext_` tool is listed and a call answers `Unknown tool`. `lan` uses only `network=lan` entries, `public` only `https` public ones. Any value other than `off` needs `BRIDGE_AUTH_TOKEN`: without a bridge token every `/mcp` caller is an admin, so the bridge refuses to start.
- **Naming:** `ext_<server>__<tool>`. The server name matches `^[a-z][a-z0-9]{0,11}$`, the remote tool name `^[A-Za-z0-9_-]{1,40}$`. No static tool may start with `ext_` (`check-tools.sh` and `TestMCPSideEffectPermissionsCoverAllTools` enforce it).
- **Pinning:** an admin pins each tool by name and the sha256 of its canonical `{name, description, inputSchema}`. A changed definition makes only that tool unavailable until it is pinned again.
- **Gates:** every `ext_` tool is side-effecting and admin-only. `tools/list` shows them only to an admin caller (admin token, open mode, local stdio), annotated `destructiveHint: true`, `readOnlyHint: false`, `openWorldHint: true`. Client and ephemeral tokens get `permission_error`. `tools/list` reads only the cached tool lists and never dials; the bridge lists every server once at start and, every 60 s, again for a server whose list is missing or stale once its backoff is over, one server at a time.
- **Output:** text only, at most 32 KiB, wrapped once as `<tool_output trust="untrusted_data">`; images, audio and resources become a placeholder, `isError` is forwarded.
- **Agent runs:** an `ext_` tool must be named exactly in the agent's `tools` (no wildcards). It needs an approved durable job unless it was pinned with `no_approval`; a durable job pauses at `waiting_approval` for such tools even when the agent has no `approvals`. A public `ext_` tool is egress-class (dropped under `--offline`, `egress: local` and route mode `local`); a `lan` one is not. `tools_unavailable` names off, unreachable and changed tools.
- **Audit:** every call and refusal is recorded as `ext_mcp_call` with `ok`, `error`, `denied` or `approval_required` and `<server>:<tool>`, plus the caller's address and client label for a `/mcp` request; arguments and output are never recorded. Registry changes are audited as admin changes with the server name as the reason (only a name that matches the server-name pattern; never the token or the URL).
- **Protocol:** the bridge offers `2025-06-18` and accepts `2025-06-18` or `2025-03-26`; the legacy HTTP+SSE transport (`2024-11-05`) is refused. The bridge's own `/mcp` still answers `initialize` with `2024-11-05`.
- **Caps:** 8 servers, 4 KiB per entry, 16 KiB registry file (`/etc/tiiny-bridge/state/external_mcp.json`), tokens in `external_mcp_tokens.json` (0600, at most 512 bytes per token and 8338 bytes per file, enough for a largest token on every server; a server is never saved when its token cannot be), 16 pins per server, 32 tools per server considered, 128 KiB per reply, two external calls at a time and one per server, one tool list fetch at a time over all servers, per-server timeout 5-660 s (default 30; a timeout after the request was sent fails that call only, while a connect failure, HTTP 5xx, 401 or 403 backs the server off).
- **LAN policy:** a `network=lan` URL must be a literal RFC1918 or ULA (`fc00::/7`) address with an explicit port other than `9891`. Loopback, link-local (also `169.254.169.254`), CGNAT `100.64.0.0/10`, multicast, the router's own addresses and every address of the Tiiny device (USB, Wi-Fi, also in a Wi-Fi-only setup, and the active device) are refused. The client dials exactly that address and port, with no proxy and no redirects, and checks the current Tiiny addresses again at each dial. Plain `http` is accepted for `lan` only, with a warning: the token and the traffic are readable on the LAN. Public entries must use `https` and pass the public fetch policy.

---

## 4. Model Pinning Watchdog (`--pinned-model`)
1. Every `--pin-interval` (default `20s`), the bridge queries `/api/v1/models/running`.
2. It verifies whether `--pinned-model` (e.g. `Qwen/Qwen3-Coder-Next`) is loaded.
3. If the model is not running, the bridge issues `POST /api/v1/models/<model_id>/start`.
4. If `start` fails (e.g. NPU memory occupied by another model) and `--pin-force-reload=true` is enabled, it performs a forced reload cycle: `POST /api/v1/models/unload_all` → `2s` wait → `POST /api/v1/models/<model_id>/start`.
5. Recovery counts and last check status are exposed under `watchdog` in `/health`.

---

## 5. Token Usage & Context Guardrails
- **Usage Tracking (`/stats` & Telegram `/usage`)**: parses `usage` fields from OpenAI completions and Responses API payloads to track cumulative prompt, completion, and total tokens. Telegram `/usage week` lists the last 7 daily buckets of the usage history (date, requests, local tokens, cloud tokens), oldest first.
- **Daily Cloud Usage (`/stats.cloud`)**: reports `input_tokens`, `output_tokens`, `daily_budget`, `remaining`, and the next UTC `resets_at`. Each bounded client entry also includes cloud input, output, and total counters. Crossing 80% and 100% emits one bridge alert per threshold per UTC day.
- **Saved Counters**: the totals, per-client usage (largest 256), the day's cloud counters and alert flags, the daily `tpd=` quota windows and the usage history are saved to `token-stats.json` in the private state directory on every hour rollover when they changed and on a graceful stop, and restored at start (file under 16 KB; see [docs/CONFIGURATION.md](docs/CONFIGURATION.md#saved-token-counters)). A restart therefore neither sends a budget alert a second time nor gives a client a fresh daily quota. A day change while the bridge was down resets the day counters as a live one does.
- **Usage History (`GET /stats/history?range=hours|days`)**: same access as `/stats` (any bridge token or the kiosk token; open when no token is configured). `range` defaults to `days`; any other value answers 400 `invalid_range` in the OpenAI error shape, and a method other than `GET`/`HEAD` answers 405 `method_not_allowed` with `Allow: GET, HEAD`. The reply lists every bucket of the window, oldest first, ending with the current UTC hour (48 buckets) or day (35 buckets); empty periods have zero counts:

  ```json
  {"range":"days","bucket_seconds":86400,"buckets":[
    {"start":"2026-12-10T00:00:00Z","requests":12,"local_tokens":3400,
     "cloud_input_tokens":900,"cloud_output_tokens":250,"errors":1}]}
  ```

  `requests` and `local_tokens` count replies whose `usage` the bridge parsed (the same source as `requests_total` and `total_tokens` in `/stats`, so a cloud reply the Anthropic adapter parses is counted there too); `cloud_input_tokens` / `cloud_output_tokens` are the cloud counters behind `/stats.cloud`; `errors` counts upstream error replies of the proxy and JSON error replies without usage. The remote CLI prints the last N daily buckets as a table with `tiiny-bridge --cli stats --days N` (N = 1..35); `stats` alone still prints `/stats`.
- **Output Cap (`--max-output-tokens`)**: caps `max_tokens` / `max_output_tokens` on incoming requests when unset or above the configured limit.
- **Context Trim (`--max-context-chars`)**: when enabled (`> 0`), preserves system/developer instructions and trims oldest conversation turns to stay within the character budget and prevent Tiiny over-context `HTTP 500` errors. An inline picture (base64) counts as at most 4000 characters, whatever its size. The Vault RAG context (`"rag": true` or `X-Tiiny-RAG: vault`) is added before the trim and counted by it: it is cut, on a UTF-8 rune boundary with a `[truncated]` marker, to the room left after the leading instructions and the newest turn, and left out when no room is left. Without a budget it is capped at 16 KiB. A failed Vault lookup adds no context.
- **Zero-Buffer Streaming Uploads**: `/v1/files`, `/manage/vault/*` and the Vault Host subdomain (`vault.*` / `kb.*`) stream request bodies directly to Tiiny without buffering in router RAM. The Vault subdomain lifts the body cap only once a request reaches its Host dispatch; every bridge route keeps the cap whatever the `Host:` header says.
- **Resource Budget**: [docs/tasks/BUDGET.md](docs/tasks/BUDGET.md) records stripped MIPS size, fake-stream RSS, goroutine recovery, and state bounds; uploads and SSE remain streaming with bounded per-line parsing.

---

## 6. Stripped-Down OpenWrt Router Profile (No DHCP)
- **Disabled services**: `dnsmasq` (DHCP/DNS server), `odhcpd`, and optionally `uhttpd`/LuCI to minimize RAM and flash footprint.
- **Verified Hardware Notes (TL-WR1043ND v1 & Tiiny Pocket Lab)**:
  - **Tiiny Power-Loss Behavior:** Verified on hardware that Tiiny AI Pocket Lab does **not** auto-power-on after an AC power cut; a physical button press is required (use a mini UPS or smart button pusher for unattended deployments).
  - **24.9 MB RAM Constraint:** Running a UPX-packed binary from `/tmp` alongside stock OpenWrt services (`~8 MB` free RAM) triggers OOM because UPX unpacks the whole binary (about 9 MB; see [the router guide](go-bridge/wr1043nd-v1-openwrt-22.03.5.md)) into anonymous RAM. Use the stripped ImageBuilder (`USE_UPX=0`) so SquashFS XZ stores `tiiny-bridge` on flash with zero UPX unpack overhead.
- **Minimal packages**:
  - `kmod-usb-net-rndis` / `kmod-usb-net-cdc-ether` (Tiiny USB networking)
  - `wpad-basic-mbedtls` (optional, for Wi-Fi STA mode)
  - `ca-bundle` (for Telegram `https://api.telegram.org` TLS verification)
  - `wireguard-tools` + `kmod-wireguard` and/or `tailscale` (remote VPN access)
- **Network**:
  - `lan`: static IP on the main router subnet (e.g. `192.168.1.250/24`) with `gateway` and `dns` pointing to the main router (`192.168.1.1`).
  - `tiinyusb` (`usb0`): `proto 'dhcp'` with **`option defaultroute '0'`** so router internet traffic stays on the main router.
- **Direct PC-to-Router LAN Mode (Point-to-Point / Offline)**:
  - The router can also be plugged **directly into a PC's Ethernet port** (no main router, no DHCP server, no internet required).
  - Configure `lan` on the router with a static IP (e.g. `192.168.1.250/24`) and set a matching static IP on the PC's Ethernet interface (e.g. `192.168.1.10/24`), using [scripts/setup-direct-lan-pc.sh](scripts/setup-direct-lan-pc.sh) on Linux workstations.
  - Enable `--offline` (`BRIDGE_OFFLINE="true"`) so internet-dependent features (`--web-tools` and outbound Telegram polling) remain cleanly disabled while all local inference (`/v1/*`, `/anthropic/*`, `/ollama/*`), control-plane (`/api/v1/*`, `/manage/*`), `/health`, `/stats`, and `--pinned-model` Watchdog traffic flows over Ethernet to `http://192.168.1.250:11435/v1`.
- **LAN Passthrough ([go-bridge/lan-passthrough.md](go-bridge/lan-passthrough.md))**:
  - **L2 Switch Passthrough**: Bridge the WAN port into `br-lan` on OpenWrt so all 5 Ethernet ports act as a wire-speed transparent switch.
  - **L3 USB Subnet Passthrough**: Forward `lan` → `tiinyusb` (`usb0`) so LAN clients can reach `172.29.41.121` directly.
  - **L7 Bridge Passthrough (`--lan-passthrough` / `BRIDGE_LAN_PASSTHROUGH="true"`)**: Relays `:11435` traffic transparently via `httputil.ReverseProxy` without JSON rewriting/normalization, while keeping `/health`, `/stats`, `--bridge-token`, and `--pinned-model` Watchdog active.
- **Restore Paths ([go-bridge/router-restore.md](go-bridge/router-restore.md), [scripts/router-restore.sh](scripts/router-restore.sh))**:
  - Supports factory reset (`firstboot -y`), clean reflash to stock OpenWrt `22.03.5` (`sysupgrade -n`), and TP-Link stock firmware restore (automatic `0x20200` bootloader header stripping + `mtd -r write`).
- **Local Domain Usage (`tiiny-bridge.local` / `tiiny.lan`)**:
  - Clients can connect via a friendly local domain instead of a raw IP:
    - **mDNS (`.local`)**: announce `tiiny-bridge.local` (`--local-domain`) via OpenWrt `umdns` (included by default in [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh); works even in Direct PC-to-Router offline mode without a DNS server).
    - **Main Router DNS / `/etc/hosts`**: map `tiiny-bridge.lan` / `*.tiiny.local` → `192.168.1.250` on the main router's `dnsmasq` or via `scripts/setup-direct-lan-pc.sh --apply-hosts`.
    - **Tailscale MagicDNS**: use `http://tiiny-router:11435/v1` remotely.
  - **Hostname-Based Protocol Dispatch (`go-bridge/domains.go`)**: routes requests by the incoming `Host:` header's first DNS label (`openai.*` → OpenAI, `anthropic.*` → Anthropic, `ollama.*` → Ollama, `auth.*` → Auth, `wifi.*` → Wi-Fi, `vault.*`/`kb.*` → Vault, `connector.*` → Connector) in addition to path prefixes.

---

## 7. Remote Access, Security & Web Tools
1. **LAN / WireGuard / Tailscale (`--bridge-token` + optional TLS)**:
   - `--bridge-token` (`BRIDGE_AUTH_TOKEN`) authenticates remote clients independently of `TIINY_API_KEY`.
   - **WireGuard split-tunnel** (`10.66.66.0/24`) or **Tailscale** (`--tailscale-only` auto-binding to `tailscale0`; advertise the USB subnet with the external `tailscale up --advertise-routes` CLI option).
   - Supports `codex` CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, **MCP** (`POST /mcp` and `--mcp-stdio` for Antigravity, Cursor, Claude Desktop), and native **TiinyOS Desktop / `tiinyos-linux`** (`--tiinyos-compat` relaying `UDP 39217`, `TCP 39218 /device.json`, `TCP 80` 18 virtual hosts + WebSockets, and `TCP 5555` box OS upgrades) as well as community clients (`tiiny-remote`, `tiiny-control-panel`).
2. **Built-in Telegram Bot (`--tg-token`, `--tg-allowed-users`)**:
   - Outbound HTTPS long polling (works behind double NAT / CGNAT with zero open ports).
   - **Strict User Whitelisting (Default-Deny)**: `--tg-allowed-users` (`TELEGRAM_ALLOWED_USERS`, comma-separated numeric `user.id`s). If empty, **all** users are blocked; unauthorized users never reach Tiiny inference or control-plane endpoints.
   - Commands: `/status`, `/models`, `/usage`, `/load <id>`, `/unload <id>`, `/interrupt`, `/web <query>`, `/ask <text>`, `/help`.
   - **Telegram Serverless (`tgcloud-bot/`) & Webhook / Async Delivery (`core.telegram.org/bots/serverless`)**:
     - **Webhook Mode (`--tg-mode webhook`, `--tg-webhook-secret`)**: `POST /telegram/webhook` verifies `X-Telegram-Bot-Api-Secret-Token` (constant-time comparison), enforces the `--tg-allowed-users` default-deny whitelist, and disables `getUpdates` polling automatically (since Telegram Bot API makes `setWebhook` and `getUpdates` mutually exclusive).
     - **Detached Async Reply to Telegram (`X-Tiiny-Telegram-Chat-ID`)**: `POST /v1/chat/completions` and `POST /v1/responses` with `X-Tiiny-Telegram-Chat-ID` verify the chat ID against `--tg-allowed-users`, return `202 Accepted` immediately with a job ID, run inference to completion using a detached context on the router, and push the result to Telegram via `sendMessage` even if the client's connection drops. At most 2 detached jobs run at once (a further request is answered with `429` and `Retry-After`), and the request body of a job is limited to 512 KiB (`413`), because the router holds both in memory.
     - **Telegram Serverless (`tgcloud-bot/`)**: Implements `tgcloud/schema.js` (`sdk/db`), `tgcloud/lib/bridge.js` (`sdk/fetch`), `tgcloud/handlers/message.js`, and Mini App `tgcloud/endpoints/{status,ask}.js` with mandatory default-deny whitelisting (`ALLOWED_USER_IDS` / `allowed_users` table) before calling `tiiny-bridge` over an HTTPS tunnel (`--bridge-token`).
     - **Command API for a relayed sender (`POST /router/telegram/command`)**: the body is `{"chat_id", "text", "sender_admin"}`. `"sender_admin": false` says that the caller (tgcloud) relays a user without admin rights; the bridge then handles the command as from a non-admin sender of its own bot: an admin command answers `403` (`admin_only`), `/model` refuses agent models, and chat, `/regenerate` and `/research` run agents without admin privilege. The reply then carries `"sender_admin": false`, so a caller can tell this bridge from an older one that ignores the field. The field can only lower privilege: `true` or no field keeps the admin context of the token. A body that is not valid JSON (for example a non-boolean `sender_admin`) answers `400` (`invalid_json`), an empty `text` `400` (`missing_text`).
     - Note: Enabling Telegram Serverless (`@BotFather` → Serverless) takes over the bot's updates; for a single bot token, choose either **router-side `getUpdates` polling**, **router-side `webhook`**, or **Telegram Serverless (`tgcloud-bot/`) + HTTPS tunnel**.
3. **Router-Side Web Tools (`--web-tools` / `TIINY_WEB_TOOLS=true`)**:
   - A `POST /v1/chat/completions` request that does not define its own `tools`, streaming or not, runs through the agent runtime as the built-in `web` agent (`handleChatWithWebTools` → `handleTiinyAgentChat`, the same path as `model: "tiiny-agent:web"`). A request with `tools`, a body that is not JSON, `X-EGRESS: local` or `--offline` mode is proxied to the device unchanged.
   - Input: the last user message is the task; the caller's system/developer messages and the newest earlier user/assistant turns (at most 16 messages, 32 KiB) are context; tool messages are dropped. A real model name in `model` is used, otherwise the bridge's default model or a loaded model; a `max_tokens` limit is kept.
   - Loop: each step is one non-streaming model call that holds the inference slot only for that call; the tool calls of a reply (at most 4 per step) run on the router, and the loop ends with the first reply without tool calls. The `web` agent has 4 steps (agents in general at most 12) and a 120-second run timeout.
   - Tools: `web_search` (DuckDuckGo Lite, titles and URLs) and `web_fetch` (SSRF-checked HTTP GET of a public `http`/`https` URL, at most 256 KiB read, HTML stripped, cut at 6000 characters). Every tool output reaches the model wrapped as untrusted data (`<tool_output ... trust="untrusted_data">`, at most 8000 bytes).
   - Network policy: the run takes the strictest of `--offline`, the calling client's route mode and its parent agent. In `local` route mode, the default of every client, the web tools are not offered and the reply names them in `tools_unavailable` (see [docs/UPGRADING.md](docs/UPGRADING.md)).
   - Reply: without `stream`, one `chat.completion` with model `tiiny-agent:web` (`finish_reason: "length"` when the steps ran out without a final answer); with `stream: true`, one SSE chunk per step, a final chunk and `[DONE]`. A run that fails is answered with `502` (`agent_run_failed`) in the OpenAI error shape, or with an error chunk once the stream has started. Each run is recorded as an agent trace.
4. **Agent Schedule and Event Triggers (`--agent-scheduler` / `TIINY_AGENT_SCHEDULER=true`, off by default)**:
   - Triggers: `schedule:hourly` (minute 0) and `schedule:daily:HH:MM` in the agent definition. Times use the fixed `--schedule-utc-offset` (`+HH:MM` / `-HH:MM`, default `+00:00`); the router has no time zone data. Nothing is scheduled while the clock is before 2025 (`isClockSane`).
   - Tick: the monitor loop (`--pin-interval`) calls `agentSchedulerTick` on every pass; each minute is checked once, and a tick that comes up to 10 minutes late checks the minutes it missed. The tick never waits for the inference slot.
   - Run rules: at most one scheduled run at a time, and none starts while the inference slot is busy. A due run waits in a queue of at most 8 for up to 30 minutes, then it is recorded as skipped. A trigger whose previous job is still queued, running or waiting for approval is skipped.
   - Privilege: a run is a durable agent job (`trigger` field set, no client) with admin privilege and the agent's own egress and tool rules. Tools in the agent's `approvals` still stop the job in `waiting_approval`; nothing is approved automatically.
   - Events (`event:<name>` triggers, same run rules): `device_down` when the device, once seen, misses 3 probes in a row on every link or the bridge fails over from USB to Wi-Fi; `device_up` when it answers again or fails back to USB; `health_incident` when a component incident opens (the `components` list of `GET /router/selftest`). Each occurrence starts a trigger once.
   - Record: `GET /router/agents/runs` returns `scheduled`, the last 32 scheduled runs (`at`, `trigger`, `agent`, `detail`, `job_id`, `outcome`).
   - Result: when a scheduled or event job ends (completed, incomplete, failed, cancelled or expired), one short message with the trigger, the agent, the outcome and the job ID goes to the Telegram admin chats (`sendBridgeAlert`, texts `telegram.agent_scheduled_result` and `telegram.agent_run_outcome.*` in the bridge language). Without a bot token the outcome is only recorded. A job that waits for approval sends nothing until it ends: an admin deny or cancel, or the 24-hour approval expiry (checked on every tick), sends the result once.

---

## 8. Repository Files
- [codex-config.example.toml](codex-config.example.toml) — Codex CLI configuration
- [test_bridge.sh](test_bridge.sh) — Live `curl` smoke-test script
- [go-bridge/main.go](go-bridge/main.go) — Go HTTP/SSE bridge, control-plane router, `529` retry, streaming uploads
- [go-bridge/auth.go](go-bridge/auth.go) — Thread-safe `AuthStore`, automatic token capture on `/manage/auth/*`, `POST /manage/auth/login`, and `--tiiny-password` auto-login
- [go-bridge/webui.go](go-bridge/webui.go) & [go-bridge/webui.html](go-bridge/webui.html) — Embedded zero-dependency WebUI (`GET /`, `GET /ui`, `/cgi-bin/luci` redirect)
- [go-bridge/router_admin.go](go-bridge/router_admin.go) — Router system info (`/router/info`), factory reset (`/router/factory-reset`), and streaming firmware restore (`/router/upload-sysupgrade`, `/router/upload-tplink`)
- [go-bridge/domains.go](go-bridge/domains.go) — `Host:`-based subdomain protocol dispatch (`openai.*`, `anthropic.*`, `ollama.*`, `auth.*`, `wifi.*`, `vault.*`, `connector.*`, `agents.*`, `p8800.*`)
- [go-bridge/tiinyos.go](go-bridge/tiinyos.go) — TiinyOS desktop / `tiinyos-linux` relay (`--tiinyos-compat`: UDP `39217`, TCP `39218`/`80`/`5555`, WebSocket tunneling)
- [go-bridge/mcp.go](go-bridge/mcp.go) — Zero-dependency MCP JSON-RPC 2.0 server (`POST /mcp` and `--mcp-stdio`)
- [go-bridge/watchdog.go](go-bridge/watchdog.go) — USB/Wi-Fi failover and Model Pinning Watchdog
- [go-bridge/telegram.go](go-bridge/telegram.go) — Built-in Telegram Bot (`polling` and `webhook` modes)
- [go-bridge/telegram_async.go](go-bridge/telegram_async.go) — Detached async inference delivery to Telegram (`X-Tiiny-Telegram-Chat-ID`)
- [tgcloud-bot/](tgcloud-bot/README.md) — Telegram Serverless (`tgcloud`) bot and Mini App endpoints
- [go-bridge/webtools.go](go-bridge/webtools.go) — Router-side `web_search` and `web_fetch`
- [go-bridge/tokens.go](go-bridge/tokens.go) — Token usage tracking and context/output guardrails
- [docs/tasks/BUDGET.md](docs/tasks/BUDGET.md) — Reproducible MIPS, RSS, stream, goroutine, and bounded-state measurements
- [go-bridge/tiiny-bridge.service](go-bridge/tiiny-bridge.service) — `systemd` unit for Linux hosts
- [go-bridge/tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) — OpenWrt `procd` init script
- [go-bridge/wireguard-setup.md](go-bridge/wireguard-setup.md) — OpenWrt WireGuard split-tunnel guide
- [go-bridge/tailscale-setup.md](go-bridge/tailscale-setup.md) — OpenWrt Tailscale setup guide
- [go-bridge/dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md) — Secondary no-DHCP OpenWrt router guide
- [go-bridge/direct-pc-lan-and-domains.md](go-bridge/direct-pc-lan-and-domains.md) — Direct PC-to-Router offline LAN & local domain guide
- [go-bridge/lan-passthrough.md](go-bridge/lan-passthrough.md) — L2 switch, L3 USB forwarding & L7 `--lan-passthrough` guide
- [go-bridge/tiinyos-compatibility.md](go-bridge/tiinyos-compatibility.md) — TiinyOS desktop & `tiinyos-linux` compatibility guide (`--tiinyos-compat`)
- [go-bridge/tiiny-interfaces.md](go-bridge/tiiny-interfaces.md) — Observed Tiiny USB (`0525:a4a1` CDC-NCM), `/30` DHCP, `device.json`, and virtual-host reference
- [go-bridge/mcp-setup.md](go-bridge/mcp-setup.md) — MCP setup guide for Antigravity & coding agents
- [go-bridge/router-restore.md](go-bridge/router-restore.md) — Router restore & rollback guide
- [scripts/setup-direct-lan-pc.sh](scripts/setup-direct-lan-pc.sh) — Linux workstation static Ethernet & `/etc/hosts` helper
- [scripts/router-restore.sh](scripts/router-restore.sh) — Safe router restore script (`factory-reset`, `stock-openwrt`, `tplink-stock`)
- [skills/](skills/) — Reusable agent skills (`agile-clean-code`, `tiiny-bridge-ops`, `tiiny-client-setup`, `tiiny-local-delegate`, `tiiny-token-budget`)

---

## 9. Ecosystem Research & Roadmap
Ideas distilled from community Tiiny tools (`0xStian/tiiny-control-panel`, `thezolon/tiiny-studio`, `CooperativePenguinToby/tiiny-web`, `JacopoSmo/tiiny-remote`, `epatel/tiiny-models`):

### Implemented in `tiiny-bridge` + Embedded WebUI
1. **1-Click System Self-Test (`GET /router/selftest`)** — verifies Router RAM, `usb0`/Tiiny IP, `:39218/device.json`, Auth Token, NPU/running models, and WireGuard/Tailscale with actionable diagnostics.
2. **Automatic NPU Model Swap (`ensureModelRunning`)** — automatically calls `unload_all` -> `start` when NPU memory is full on client/MCP/WebUI inference requests, ignoring `"pending"` models in `/api/v1/models/running` (`120s` load deadline).
3. **MCP Tools (`POST /mcp`, `--mcp-stdio`)** — with any client token: `tiiny_health`, `tiiny_stats`, `tiiny_list_models`, `tiiny_npu_status`, `tiiny_sys_status`, `tiiny_vault_query`, `job_status`, `job_result`, and `tiiny_webapp_control` for `list` / `running`. With the admin token only: `route_set`, `tiiny_model_control`, `tiiny_chat`, `tiiny_generate_image`, `tiiny_tts`, `tiiny_model_test`, `agent_run`, `tiiny_hf_pull`, `tiiny_hf_delete`, `tiiny_hf_ps`, `tiiny_hf_load`, `tiiny_hf_unload`, `tiiny_memory`, `tiiny_webapp_control` for `start` / `stop`, and the `local_*` tools (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm`, `local_agent_task`). The `local_*` file tools need `TIINY_MCP_ROOT` on the bridge. See [go-bridge/mcp-setup.md](go-bridge/mcp-setup.md).
4. **Quick Chat Controls** — System Prompt, Temperature, `enable_thinking` toggle, `reasoning_content` display, and 1-click HU/EN Translate.
5. **Multimodal + Store** — Text-to-Image (`/v1/images/generations`), TTS (`/v1/audio/speech`), OCR -> Vault export, `.srt`/`.vtt` subtitles, model benchmark (`tok/s`), and Store model download/delete.
6. **Idle Model Auto-Unload (`--idle-unload-minutes`)** — automatically unloads NPU models after configurable inactivity (`15m` default) to save power/heat.
7. **Per-Client Usage Breakdown (`GET /stats`)** — tracks request and token usage per client (`X-Tiiny-Client` or `User-Agent`) under `clients`.
8. **Helper Fast-Model Routing (`--helper-model` / `TIINY_HELPER_MODEL`)** — routes `X-Tiiny-Helper: true` or `model: "helper"` / `"fast"` requests to a fast secondary model.
9. **Router Admin Concurrency Guard (`adminSem`)** — caps concurrent `/router/*` admin calls to protect 400 MHz single-core OpenWrt routers.
10. **Tiiny OS `0.1.39` OpenAPI Integrations** — `/api/v1/sys/ac_power/`, `/api/v1/sys/status`, `/api/v1/sys/storage/agent`, `/api/v1/webapp/`, `/api/v1/chat/history/` across WebUI, Telegram (`/power`, `/sysstatus`), and MCP (`tiiny_sys_status`, `tiiny_webapp_control`, `tiiny_generate_image`, `tiiny_tts`).
11. **Multipart ASR Auto-Load & `/v1/responses` Parity** — 4 KB `io.MultiReader` peek (`peekMultipartModel`) for `/v1/audio/*`, plus `prepareInferenceMap`, `acquireInferenceSlot`, and `529` retry in `handleResponsesViaChat`.
12. **Scoped Client Tokens, Stream Usage, Persistent TLS & Streaming WebTools** — `--client-tokens`, SSE/NDJSON `RecordStreamLineUsage`, Anthropic/Ollama guardrails, `/etc/tiiny-bridge/` TLS persistence, `helper_model` UI/settings, TTS `Base` voice handling, and SSE `--web-tools`.
13. **Fallback Model Chain (`--fallback-chain` / `TIINY_FALLBACK_CHAIN`)** — retries once on the next configured model after exhausted `529`, unload, or OOM responses. `X-Tiiny-Served-By` always uses `local:<model>` or `cloud:<provider>`.
14. **Brute-Force Protection (`N4`)** — bounded per-IP auth-failure tracking with a five-minute window, exponential backoff, 15-minute lockout, loopback exemption, and Telegram lockout notification.
15. **Weak-Model Tool Calling (`Q3`)** — bounded strict-JSON tool emulation, Anthropic/OpenAI normalization, and one malformed-tool-JSON repair retry.
16. **Structured Output (`Q4` / `X-JSON`)** — JSON Schema prompting, Ollama grammar forwarding, recursive validation, one repair retry, and normalized failure for invalid model output.
17. **Model-Test Comparison Reporting (`M4`)** — sortable best-value leaderboards, JSON/Markdown/CSV export, saved-suite reruns, and regression comparisons with new-failure detection.
18. **Deterministic Mock Runtime (`X-MOCK`)** — opt-in `tiiny-mock` OpenAI/Anthropic/Ollama responses for offline CI and app tests, including streams, tools, and JSON-schema requests.
19. **Read-Only Kiosk Mode (`X-KIOSK`)** — `BRIDGE_KIOSK_TOKEN` / `--kiosk-token` grants only explicit GET/HEAD status routes; `?kiosk=1` hides mutating WebUI controls, auto-refreshes telemetry, sends only GET/HEAD requests, and uses only a kiosk token entered in that view (never a stored admin token).
20. **Telegram Live Status (`L-TG-2`)** — one pinned, change-aware status message per allowed admin chat with model/transport/queue/usage/error fields and inline action buttons.
21. **Telegram Forward-to-Process (`L-TG-5`)** — bounded forwarded text/media extraction with summarize, translate, task extraction, explain, Vault upload, and reply-draft actions.
22. **Serverless Telegram Reliability (`SV3`)** — Telegram update dedupe, durable pending requests, bounded task retries, offline/final-failure notices, and detached bridge-to-Telegram delivery.
23. **Telegram Mini App (`SV5` / `S5`)** — no-build Dashboard/Chat/Models/Approvals UI, verified serverless endpoints, and pure JavaScript tests for whitelist, UTF-16-safe splitting, and command parsing.
24. **Serverless Telegram Interactivity (`SV4`)** — callback forwarding, `kv`-held two-minute dangerous-action approvals, bridge approval resolution, and whitelisted personalized inline queries.
25. **Serverless Data Model (`SV6`)** — roles/quotas, chat settings, 100-entry per-chat history pruning, usage and alert state, plus history/settings Mini App endpoints.
26. **Background Supervision (`O1`)** — one `goSafe` helper for every production goroutine, panic recovery counters, bounded stack logs, restart backoff for long loops, short-job failure callbacks, and normalized HTTP panic responses.
27. **Tiiny Credential Refresh (`O2` auth slice)** — one upstream `401` retry using only the configured Tiiny password, with a 30-second refresh cooldown and no client-secret forwarding to device login.
28. **Component Health Registry (`O2`)** — scheduled probes and three-per-hour repair budgets for device, auth, model, OpenWebUI, clock, DynDNS, memory, tmpfs, and Telegram, exposed through health and self-test responses with audit entries and one Telegram alert to the admin chats when an incident opens and one when it closes, in the bridge default language (`--lang`).
29. **Circuit Breakers and Degraded Mode (`O3`)** — per-upstream open/half-open state, five-failure threshold, 30-second probe window, fast normalized `503`, and P8 fallback with `X-Tiiny-Degraded`.
30. **MCP Authorization Scope** — tool definitions advertise read-only/destructive hints, and `/mcp` side-effecting tools require the admin bridge token (direct U4 execution remains separately approval-gated).
31. **Telegram Route Scope (`SW-1` follow-up)** — explicit per-client names, admin-chat gating, confirmation for every mode, and anonymous per-client hash keys.
32. **OpenWebUI Credential Rollback (`R2`)** — definite password-update rejection restores/removes the persisted credential and fails closed; only transport ambiguity keeps the new credential.
33. **Private Crash/State Storage** — bridge state and crash diagnostics use atomic `0600` files in a `0700` private state directory; no `/tmp` fallback, and panic values are omitted from crash files.
34. **Configurable Vision Routing (`Q1`)** — `--vision-model` / `TIINY_VISION_MODEL` selects the `tiiny-auto` model for image content and falls back to `--default-model`.
35. **Deterministic Route Expiry** — route TTLs use an injectable store clock and revert to `local` at the exact expiry boundary.
36. **SW-5 Switch Safety** — per-client JSON alias editing, local egress enforcement, web-tool suppression, and coding-agent quality gating for `auto`.
37. **One-command Route Switching (`SW-4`)** — `cli use` changes multiple named tool clients, accepts TTLs, prints exact previous/current values, and emits undo commands.
38. **Tiiny Local Hook (`V-LM-1`)** — Claude hook interception, bounded local agent sessions, default-deny read-only PC tools, `.tiiny` artifacts, expiry, and block/cloud failure policy.
39. **Full Local Claude Launcher (`V-LM-3`)** — `claude-tiiny` launches Claude against the bridge Anthropic adapter, strips cloud/OAuth environment values, and documents the unsupported gateway.
40. **Deterministic Router Budget** — bounded SSE line parsing, token/route/audit stores, and a fake-only five-stream RSS/goroutine regression test documented in [docs/tasks/BUDGET.md](docs/tasks/BUDGET.md).
41. **Security/Clean-Code Verification Gate** — focused auth, MCP, SSRF, rotation, lockout, route, upload, resource, and refactor regressions keep Go coverage at or above 65% through `scripts/verify.sh`.
42. **WireGuard Peer QR Code** — `POST /router/vpn` with `add_peer` returns the peer configuration as `qr_svg` (pure-Go QR generator in `go-bridge/qr.go`), except when the request sets `"omit_qr": true` (the Telegram bot does), which leaves `qr_svg` out. Without `allowed_ip` the peer gets the next free address in the wg0 subnet; an `allowed_ip` that overlaps another peer or the router answers `409` (`wireguard_address_in_use`), and a full subnet `409` (`wireguard_subnet_full`). The WebUI shows the QR code on request next to the `.conf` download and copy controls.
