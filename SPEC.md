# Tiiny Local Bridge — Technical Specification

## 1. Overview and Goals
**Tiiny Local Bridge (`tiiny-bridge`)** is a lightweight, zero-dependency **Go** local adapter and network gateway (with a Python 3 reference prototype) that unifies communication between Tiiny AI Pocket Lab endpoints and external clients (OpenAI Codex CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, `tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`, and Telegram).

The primary deployment target is a **stripped-down OpenWrt router** that:
- Connects to the Tiiny device over **USB-C and/or Wi-Fi**,
- Operates **without a DHCP server** as a secondary device plugged into a main router's LAN (dumb AP / USB-to-LAN appliance),
- Exposes secure remote access via **WireGuard split-tunnel**, **Tailscale** (no port-forwarding required), and a built-in **Telegram Bot**,
- Runs a **Model Pinning Watchdog** to keep a chosen model loaded on Tiiny with automatic forced recovery (`unload_all` → `start`),
- Enforces **token usage tracking and context/output guardrails** (`--max-output-tokens`, `--max-context-chars`, `/stats`).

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
| Route | Target (`Host` header) | Purpose |
|---|---|---|
| `/v1/*` | `openai.api.tiiny` | OpenAI inference (`/v1/models`, `/v1/chat/completions`, `/v1/responses` adapter, `/v1/embeddings`, `/v1/files`, etc.) |
| `/anthropic/*` | `anthropic.api.tiiny` | Anthropic Messages API (`/v1/messages`) |
| `/ollama/*` | `ollama.api.tiiny` | Ollama API (`/api/chat`) |
| `/api/v1/*` | active device IP | Models (`download`, `start`, `stop`, `unload_all`, `interrupt_all`), NPU status, tasks, reboot/shutdown |
| `/manage/auth/*` | `auth.api.tiiny.local` | Device activation, account & password management |
| `/manage/wifi/*` | `wifi.api.tiiny` | Tiiny Wi-Fi toggle, scan, connect/disconnect |
| `/manage/vault/*` | `kb.tiiny.local` | Vault files, semantic search, Profile (`/kb/user-context`) |
| `/manage/connector/*` | `connector.api.tiiny` | External connectors & custom MCP configuration |
| `/device.json` | `<active-ip>:39218` | Device discovery metadata |
| `/health` | local + probe | Active transport (`usb`/`wifi`), Tailscale IP, and Watchdog status |
| `/stats` | local | Cumulative token usage (`prompt_tokens`, `completion_tokens`, `total_tokens`) and request counts |

---

## 4. Model Pinning Watchdog (`--pinned-model`)
1. Every `--pin-interval` (default `20s`), the bridge queries `/api/v1/models/running`.
2. It verifies whether `--pinned-model` (e.g. `Qwen/Qwen3-Coder-Next`) is loaded.
3. If the model is not running, the bridge issues `POST /api/v1/models/<model_id>/start`.
4. If `start` fails (e.g. NPU memory occupied by another model) and `--pin-force-reload=true` is enabled, it performs a forced reload cycle: `POST /api/v1/models/unload_all` → `2s` wait → `POST /api/v1/models/<model_id>/start`.
5. Recovery counts and last check status are exposed under `watchdog` in `/health`.

---

## 5. Token Usage & Context Guardrails
- **Usage Tracking (`/stats` & Telegram `/usage`)**: parses `usage` fields from OpenAI completions and Responses API payloads to track cumulative prompt, completion, and total tokens.
- **Output Cap (`--max-output-tokens`)**: caps `max_tokens` / `max_output_tokens` on incoming requests when unset or above the configured limit.
- **Context Trim (`--max-context-chars`)**: when enabled (`> 0`), preserves system/developer instructions and trims oldest conversation turns to stay within the character budget and prevent Tiiny over-context `HTTP 500` errors.
- **Zero-Buffer Streaming Uploads**: `/v1/files` and `/manage/vault/*` stream request bodies directly to Tiiny without buffering in router RAM.

---

## 6. Stripped-Down OpenWrt Router Profile (No DHCP)
- **Disabled services**: `dnsmasq` (DHCP/DNS server), `odhcpd`, and optionally `uhttpd`/LuCI to minimize RAM and flash footprint.
- **Minimal packages**:
  - `kmod-usb-net-rndis` / `kmod-usb-net-cdc-ether` (Tiiny USB networking)
  - `wpad-basic-mbedtls` (optional, for Wi-Fi STA mode)
  - `ca-bundle` (for Telegram `https://api.telegram.org` TLS verification)
  - `wireguard-tools` + `kmod-wireguard` and/or `tailscale` (remote VPN access)
- **Network**:
  - `lan`: static IP on the main router subnet (e.g. `192.168.1.250/24`) with `gateway` and `dns` pointing to the main router (`192.168.1.1`).
  - `tiinyusb` (`usb0`): `proto 'dhcp'` with **`option defaultroute '0'`** so router internet traffic stays on the main router.

---

## 7. Remote Access, Security & Web Tools
1. **LAN / WireGuard / Tailscale (`--bridge-token` + optional TLS)**:
   - `--bridge-token` (`BRIDGE_AUTH_TOKEN`) authenticates remote clients independently of `TIINY_API_KEY`.
   - **WireGuard split-tunnel** (`10.66.66.0/24`) or **Tailscale** (`--tailscale-only` auto-binding to `tailscale0` + `--advertise-routes` for the USB subnet).
   - Supports `codex` CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, and community clients (`tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`) when L3 forwarding/subnet routing is enabled.
2. **Built-in Telegram Bot (`--tg-token`, `--tg-allowed-users`)**:
   - Outbound HTTPS long polling (works behind double NAT / CGNAT with zero open ports).
   - **Strict User Whitelisting (Default-Deny)**: `--tg-allowed-users` (`TELEGRAM_ALLOWED_USERS`, comma-separated numeric `user.id`s). If empty, **all** users are blocked; unauthorized users never reach Tiiny inference or control-plane endpoints.
   - Commands: `/status`, `/models`, `/usage`, `/load <id>`, `/unload <id>`, `/interrupt`, `/web <query>`, `/ask <text>`, `/help`.
   - **Planned — Telegram Serverless (`tgcloud`) & Async Delivery (`core.telegram.org/bots/serverless`)**:
     - **Telegram Serverless (`tgcloud`) Integration**: Telegram Serverless runs JavaScript modules (`tgcloud/schema.js`, `handlers/message.js`, `endpoints/`, `lib/`) inside Telegram's V8 isolate with a built-in SQLite database (`sdk/db`), Mini App hosting (`https://app<app_id>.tgcloud.ai/`), and outbound `sdk/fetch`.
     - **Serverless Whitelisting (Mandatory)**: Both `handlers/*` (checking `message.from.id` against `ALLOWED_USER_IDS` / `allowed_users` table in `sdk/db`) and Mini App `endpoints/*` (verifying Telegram `initData` + `user.id` allowlist) MUST enforce default-deny whitelisting before calling `tiiny-bridge`, ensuring unauthorized users cannot access Tiiny resources without explicit approval.
     - **How it pairs with `tiiny-bridge`**: Because `tgcloud` runs in Telegram's cloud, it cannot reach a private LAN/Tailscale IP directly unless `tiiny-bridge` is exposed via a secure HTTPS tunnel (e.g. Cloudflare Tunnel / Tailscale Funnel) protected by `--bridge-token` (`BRIDGE_AUTH_TOKEN`). With that tunnel in place:
       - `tgcloud` acts as an always-on frontend + SQLite queue/history store even when the user's workstation or home connection is unstable.
       - A Telegram Mini App (`Telegram.WebApp.Serverless.call` → `endpoints/`) can serve as a mobile control panel calling `/health`, `/stats`, `/api/v1/models/*`, and `/v1/chat/completions` on `tiiny-bridge`.
       - Note: Enabling Telegram Serverless (`@BotFather` → Serverless) takes over the bot's updates; for a single bot token, choose either **router-side `getUpdates` polling** (zero cloud, zero tunnels) or **Telegram Serverless (`tgcloud`) + HTTPS tunnel**.
     - **Webhook & Detached Async Reply**: Support `POST /telegram/webhook` (validating `X-Telegram-Bot-Api-Secret-Token`, `1–256` chars `[A-Za-z0-9_-]`, ports `443`/`80`/`88`/`8443`) and an async callback header (`X-Tiiny-Telegram-Chat-ID`) so long-running Tiiny generations complete on the router and push results to Telegram even if the client's connection drops mid-stream.
3. **Router-Side Web Tools (`--web-tools` / `TIINY_WEB_TOOLS=true`)**:
   - Injects `web_search` (DuckDuckGo Lite) and `web_fetch` (HTTP GET + HTML stripping) into non-streaming `/v1/chat/completions` calls that do not already define `tools` (up to 4 tool rounds).

---

## 8. Repository Files
- [bridge.py](bridge.py) — Python 3 reference prototype
- [codex-config.example.toml](codex-config.example.toml) — Codex CLI configuration
- [test_bridge.sh](test_bridge.sh) — Live `curl` smoke-test script
- [go-bridge/main.go](go-bridge/main.go) — Go HTTP/SSE bridge, control-plane router, `529` retry, streaming uploads
- [go-bridge/watchdog.go](go-bridge/watchdog.go) — USB/Wi-Fi failover and Model Pinning Watchdog
- [go-bridge/telegram.go](go-bridge/telegram.go) — Built-in Telegram Bot
- [go-bridge/webtools.go](go-bridge/webtools.go) — Router-side `web_search` and `web_fetch`
- [go-bridge/tokens.go](go-bridge/tokens.go) — Token usage tracking and context/output guardrails
- [go-bridge/tiiny-bridge.service](go-bridge/tiiny-bridge.service) — `systemd` unit for Linux hosts
- [go-bridge/tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) — OpenWrt `procd` init script
- [go-bridge/wireguard-setup.md](go-bridge/wireguard-setup.md) — OpenWrt WireGuard split-tunnel guide
- [go-bridge/tailscale-setup.md](go-bridge/tailscale-setup.md) — OpenWrt Tailscale setup guide
- [go-bridge/dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md) — Secondary no-DHCP OpenWrt router guide
- [skills/](skills/) — Reusable agent skills (`tiiny-bridge-ops`, `tiiny-token-budget`, `tiiny-client-setup`)
