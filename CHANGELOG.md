# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Added built-in **HTTPS Proxy** (`--tls-auto` / `BRIDGE_TLS_AUTO=true` self-signed ECDSA P-256 cert generator) and **DynDNS updater** for **DuckDNS** and **dynv6** (`--dyndns-provider`, `--dyndns-domain`, `--dyndns-token`, `GET`/`POST /router/dyndns`) in [https_dyndns.go](go-bridge/https_dyndns.go), [main.go](go-bridge/main.go), [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt), [webui.html](go-bridge/webui.html), and `TestDynDNSAndSelfSignedCert` in [main_test.go](go-bridge/main_test.go).
- Added **1-Click System Self-Test** (`GET /router/selftest`), automatic NPU model swapping (`unload_all` -> `start` in [watchdog.go](go-bridge/watchdog.go)), MCP `tiiny_npu_status` & `tiiny_vault_query` tools in [mcp.go](go-bridge/mcp.go), Quick Chat System Prompt / Temperature / Translate controls, Online Store model download trigger in [webui.html](go-bridge/webui.html), and Ecosystem Research Roadmap in [SPEC.md](SPEC.md).
- Added **Thinking (`enable_thinking`) toggle** in Quick Chat, **Model Delete** (`DELETE /api/v1/models/{id}` with confirmation), and **Installed Apps & WebApps Start/Stop** (`/api/v1/apps`, `/api/v1/webapp/start|stop`) in [webui.html](go-bridge/webui.html).
- Added **Text-to-Speech (TTS)** player (`/v1/audio/speech`), **Model Benchmark (`tok/s`)**, **Chat Thinking (`reasoning_content`)** display, **Power Off Tiiny (`/api/v1/sys/shutdown/`)**, and `Qwen/Qwen3.6-35B-A3B` default OCR in [webui.html](go-bridge/webui.html).
- Added `WITH_WIREGUARD=1` (`kmod-wireguard`, `wireguard-tools`) to [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh), `GET /router/vpn` in [router_admin.go](go-bridge/router_admin.go), **Remote Access (WireGuard & Tailscale)** card, live **Tiiny CPU/NPU/RAM + Router RAM** progress meters, and **Text-to-Image (`/v1/images/generations`)** UI in [webui.html](go-bridge/webui.html).
- Added in-memory ring-buffer logging (`GET`/`DELETE /router/logs` in [logbuf.go](go-bridge/logbuf.go)), upstream `>= 400` error body previews in [main.go](go-bridge/main.go), a **Live Bridge Logs** card, and an explicit missing-token banner in [webui.html](go-bridge/webui.html).
- Added **Vault Content Explorer** (inline file preview, Memories, Facts, Conversations, User Context, Profile, Backup download) and **Tiiny Hardware, Storage & WebApps** controls (`/api/v1/sys/storage*`, `performance`, `device_info`, `webapp/running`, `chat/history/sessions`, `sys/reboot/`) in [webui.html](go-bridge/webui.html).
- Added Router Wi-Fi toggle (`GET`/`POST /router/wifi`, disabled by default at firstboot in [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh)), dynamic model `<select>` dropdowns across all WebUI tabs, OCR document export (`.txt`/`.md` + 1-click **Save OCR Doc to Vault**), and **Subtitles Generation (`.srt` / `.vtt`)** in [webui.html](go-bridge/webui.html).
- Added zero-setup auto-auth & auto-model-load: clients (Codex CLI, Claude Code, MCP `tiiny_chat`, OpenAI/Anthropic/Ollama) can send their Tiiny password or token + desired `model` directly, and `tiiny-bridge` automatically captures the token (`ensureAuthFromRequest` in [auth.go](go-bridge/auth.go)) and starts the requested model if not yet running (`ensureModelRunning` in [watchdog.go](go-bridge/watchdog.go), `TestAutoLoadModelOnChat` in [main_test.go](go-bridge/main_test.go)).
- Added persistent Tiiny login (`persist: true` on `POST /manage/auth/login` saving `TIINY_PASSWORD` + `TIINY_API_KEY` to `/etc/init.d/tiiny-bridge`) and a **Telegram Serverless (`tgcloud-bot`)** configuration card (`BRIDGE_AUTH_TOKEN`) in [webui.html](go-bridge/webui.html) and [router_admin.go](go-bridge/router_admin.go).
- Added **Telegram Bot** configuration endpoint (`GET`/`POST /router/telegram` in [router_admin.go](go-bridge/router_admin.go), `TestRouterTelegramStatus` in [main_test.go](go-bridge/main_test.go)) and **Telegram Bot** tab in [webui.html](go-bridge/webui.html) with Bot Token / Allowed Users / Mode / Offline toggle + full command & async header reference.
- Added **OCR & Speech (ASR)** support: streaming pass-through for `/v1/audio/` uploads in [main.go](go-bridge/main.go) and an **OCR & Speech (ASR)** WebUI tab in [webui.html](go-bridge/webui.html) supporting image-to-text OCR (`zai-org/GLM-OCR`, `Qwen/Qwen3.6-35B-A3B` via `image_url`) and audio/microphone speech-to-text (`openai/Whisper-large-v3-turbo`, `Qwen/Qwen3-ASR-1.7B` via `/v1/audio/transcriptions`), plus a user-friendly **Vault File Manager** (`kb/upload`, `kb/sources/files`, `kb/files/{id}`, `DELETE`, `kb/query`) and readable output formatting.
- Added automatic Tiiny device discovery (`/router/devices`, `/router/devices/select`, USB `/30` peer auto-detection, UDP `39217` probe, and automatic failover in [discover.go](go-bridge/discover.go) and [watchdog.go](go-bridge/watchdog.go)), plus `GOMEMLIMIT=10MiB` / `GOGC=15` in [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) for 24.9 MB RAM stability.
- Added comprehensive embedded WebUI (`GET /`, `GET /ui`, `/cgi-bin/luci` redirect) in [webui.go](go-bridge/webui.go) and [webui.html](go-bridge/webui.html) covering live telemetry (`/health`, `/stats`, `/device.json`, NPU), runtime modes/guardrails, Client Connect snippets, discovered Tiiny devices, password login/token capture, downloaded & online model lists (`/api/v1/models`, `/api/v1/models/online_models`), live/persisted **Auto-Start / Watchdog** (`GET`/`POST /router/autostart`), quick chat, Wi-Fi/Vault, full router firmware restore, and an **All Features & API** catalog tab with interactive endpoint & MCP `tools/list` testing.
- Added OpenWrt router management & firmware restore endpoints in [router_admin.go](go-bridge/router_admin.go) (`/router/info`, `/router/factory-reset`, `/router/upload-sysupgrade`, `/router/upload-tplink` with `0x20200` bootloader stripping) and unit tests `TestWebUIServed`, `TestRouterInfoAndResetGuard` in [main_test.go](go-bridge/main_test.go).
- Added automatic Tiiny token capture & login flow in [auth.go](go-bridge/auth.go) and [main.go](go-bridge/main.go): captures tokens/API keys returned by `/manage/auth/*` (login `/api/v1/account/auth` or registration `/api/v1/account/set_main_password`), adds `POST /manage/auth/login` (authenticates, captures token, and fetches `/api/v1/connect`), adds `--tiiny-password` (`TIINY_PASSWORD`) startup auto-login, exposes `tiiny_token_loaded` on `/health`, and adds `TestAuthTokenCaptureAndLogin` in [main_test.go](go-bridge/main_test.go).
- Documented all observed Tiiny hardware, USB CDC-NCM (`0525:a4a1`), `/30` `usb0` DHCP (`172.27.3.45` / `172.27.3.46`), `device.json`, and virtual-host interfaces in [tiiny-interfaces.md](go-bridge/tiiny-interfaces.md).
- Added `kmod-usb-net-cdc-ncm` (verified on `aroaxa's Tiiny` USB `0525:a4a1` CDC-NCM `/30` interface `172.27.3.45`) to [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh) and [wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md).
- Documented verified hardware findings in [SPEC.md](SPEC.md) and [wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md): Tiiny does not auto-power-on after AC power loss, and TL-WR1043ND v1 (`24.9 MB` RAM) should use stripped SquashFS XZ (`USE_UPX=0`) rather than UPX-in-`/tmp` to avoid OOM.
- Added zero-dependency MCP (Model Context Protocol) JSON-RPC 2.0 server in [mcp.go](go-bridge/mcp.go) and [main.go](go-bridge/main.go) (`POST /mcp` and `--mcp-stdio` / `--mcp-url`) exposing `tiiny_health`, `tiiny_stats`, `tiiny_list_models`, `tiiny_model_control`, and `tiiny_chat`, plus [mcp-setup.md](go-bridge/mcp-setup.md) (including MCP vs. primary-provider guidance), [tiiny-client-setup](skills/tiiny-client-setup/SKILL.md) Section 6, and unit tests `TestMCPInitializeAndListTools` and `TestMCPCallTools` in [main_test.go](go-bridge/main_test.go).
- Added TL-WR1043ND v1 restore script [router-restore.sh](scripts/router-restore.sh) (`factory-reset`, `stock-openwrt`, `tplink-stock` with `0x20200` bootloader stripping) and guide [router-restore.md](go-bridge/router-restore.md).
- Added LAN passthrough support: `--lan-passthrough` (`BRIDGE_LAN_PASSTHROUGH=true`) transparent L7 proxy in [main.go](go-bridge/main.go) and [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt), `TestLanPassthroughMode` in [main_test.go](go-bridge/main_test.go), and L2 switch / L3 USB / L7 passthrough guide in [lan-passthrough.md](go-bridge/lan-passthrough.md).
- Implemented native TiinyOS desktop & `tiinyos-linux` compatibility mode (`--tiinyos-compat`) in [tiinyos.go](go-bridge/tiinyos.go) and [main.go](go-bridge/main.go): UDP `39217` discovery relay, TCP `39218` `/device.json` IP rewrite, transparent TCP `80` / `5555` virtual-host & WebSocket (`101 Switching Protocols`) reverse proxy via `httputil.ReverseProxy`, plus `agents.*` / `p8800.*` host dispatch in [domains.go](go-bridge/domains.go).
- Added `TIINYOS_COMPAT` and default USB IP `172.29.41.121` to [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt), `--tiinyos-hosts` flag to [setup-direct-lan-pc.sh](scripts/setup-direct-lan-pc.sh), and guide [tiinyos-compatibility.md](go-bridge/tiinyos-compatibility.md).
- Added unit tests `TestTiinyOSDiscoveryRewrite`, `TestTiinyOSVHostAndWebSocket`, and `TestTiinyOSUDPRelay` in [main_test.go](go-bridge/main_test.go).
- Implemented `Host:`-based subdomain protocol dispatch (`openai.*`, `anthropic.*`, `ollama.*`, `auth.*`, `wifi.*`, `vault.*`/`kb.*`, `connector.*`) in [domains.go](go-bridge/domains.go).
- Implemented `--local-domain` (`BRIDGE_LOCAL_DOMAIN`) and `--offline` (`BRIDGE_OFFLINE`) Direct PC-to-Router offline LAN mode in [main.go](go-bridge/main.go) and [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) (disabling outbound Telegram polling and `--web-tools` while advertising `local_domain` and `offline_mode` on `/health`).
- Added OpenWrt `umdns` (`WITH_MDNS=1`) and hostname `uci-defaults` configuration to [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh).
- Added Linux workstation helper [setup-direct-lan-pc.sh](scripts/setup-direct-lan-pc.sh) and guide [direct-pc-lan-and-domains.md](go-bridge/direct-pc-lan-and-domains.md).
- Added unit tests `TestClassifyHostProtocol`, `TestHostBasedRouting`, and `TestOfflineModeDisablesWebTools` in [main_test.go](go-bridge/main_test.go).

## [0.2.0] - 2026-12-07

### Added
- UPX-compressed MIPS release binaries (`tiiny-bridge-linux-mips-upx` shrinking `6.88 MB` → `1.56 MiB` and `tiiny-bridge-linux-mipsle-upx`) and automated GitHub Release publishing on `v*` tags in [ci.yml](.github/workflows/ci.yml).
- Automated stripped OpenWrt 22.03.5 (`ath79/generic`) ImageBuilder script for TP-Link TL-WR1043ND v1 in [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh).
- Dual-link transport manager (`--device-ip` USB primary + `--wifi-ip` Wi-Fi failover/alternative) in [watchdog.go](go-bridge/watchdog.go) with live `active_transport`, `usb_reachable`, and `wifi_reachable` reporting on `/health`.
- Model Pinning Watchdog (`--pinned-model`, `--pin-interval`, `--pin-force-reload`) in [watchdog.go](go-bridge/watchdog.go) to keep a target model loaded on Tiiny and automatically recover via `start` (or `unload_all` followed by `start`) if unloaded.
- Zero-dependency built-in Telegram Bot (`--tg-token`, `--tg-allowed-users`, `--tg-model`) in [telegram.go](go-bridge/telegram.go) supporting `/status`, `/models`, `/load`, `/unload`, `/interrupt`, `/web`, `/ask`, and direct chat with strict numeric user ID allowlisting.
- Built-in internet browsing for Tiiny models in [webtools.go](go-bridge/webtools.go): `--web-tools` (`TIINY_WEB_TOOLS=true`) injects `web_search` (DuckDuckGo Lite) and `web_fetch` tools into `/v1/chat/completions` when no client tools are provided, plus `/web <query>` in Telegram.
- Transparent `529` (`Retry-After`) retry during model loading, `X-Tiiny-Model-Instance` header forwarding, zero-buffer streaming for `/v1/files` and `/manage/vault/*`, and `/manage/vault/*` (`kb.tiiny.local`) + `/manage/connector/*` (`connector.api.tiiny`) routing in [main.go](go-bridge/main.go).
- Tailscale support: `--tailscale-only` (`BRIDGE_TAILSCALE_ONLY=true`) auto-binding to `tailscale0` IPv4, `tailscale_ip` reporting in `/health`, and OpenWrt setup guide in [tailscale-setup.md](go-bridge/tailscale-setup.md).
- Token usage tracking (`/stats` endpoint and Telegram `/usage` command) and context/output guardrails (`--max-output-tokens`, `--max-context-chars`) in [tokens.go](go-bridge/tokens.go) to prevent over-context `HTTP 500` errors.
- Reusable agent skills in `skills/`: [agile-clean-code](skills/agile-clean-code/SKILL.md), [tiiny-bridge-ops](skills/tiiny-bridge-ops/SKILL.md), [tiiny-token-budget](skills/tiiny-token-budget/SKILL.md), and [tiiny-client-setup](skills/tiiny-client-setup/SKILL.md).
- Mandatory Agile Clean Code / anti-spaghetti directive and repository-level coding-agent token-efficiency rules in [AGENTS.md](AGENTS.md).
- Added `--model-map` (`TIINY_MODEL_MAP`) and `--default-model` (`TIINY_DEFAULT_MODEL`) model rewriting in [main.go](go-bridge/main.go) and [tokens.go](go-bridge/tokens.go).
- Added Go unit tests in [main_test.go](go-bridge/main_test.go) and GitHub Actions CI workflow in [ci.yml](.github/workflows/ci.yml) (`go test` + `amd64`/`arm64`/`mips` builds).
- Added stripped OpenWrt 22.03.5 (`ath79/generic`) guide for TP-Link TL-WR1043ND v1 (`GOARCH=mips GOMIPS=softfloat`) in [wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md).
- Implemented Telegram webhook mode (`--tg-mode webhook`, `--tg-webhook-secret`, `POST /telegram/webhook` with `X-Telegram-Bot-Api-Secret-Token` verification) in [telegram.go](go-bridge/telegram.go) and [main.go](go-bridge/main.go).
- Implemented detached async Telegram result delivery (`X-Tiiny-Telegram-Chat-ID` returning `202 Accepted` and pushing completions via `sendMessage`) in [telegram_async.go](go-bridge/telegram_async.go).
- Added Telegram Serverless (`tgcloud`) scaffold in [tgcloud-bot/](tgcloud-bot/README.md) (`schema.js`, `lib/bridge.js`, `handlers/message.js`, `endpoints/{status,ask}.js`) with mandatory default-deny user whitelisting.
- Added unit tests `TestVerifyWebhookSecret`, `TestTelegramWebhookSecurity`, and `TestAsyncTelegramWhitelist` in [main_test.go](go-bridge/main_test.go), plus `TELEGRAM_MODE` and `TELEGRAM_WEBHOOK_SECRET` in [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt).

### Changed
- Translated all documentation (`SPEC.md`, `dumb-ap-router-setup.md`, `wireguard-setup.md`, `tailscale-setup.md`) and OpenWrt service comments to English.
- Expanded [AGENTS.md](AGENTS.md) and all three skills in `skills/` with explicit step-by-step playbooks, repository maps, architecture invariants, and copy-pasteable verification commands for coding LLMs.
- Secondary no-DHCP OpenWrt router setup guide in [dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md) (static LAN IP, `dnsmasq` disabled, `usb0` with `defaultroute '0'`).
- Full project specification in [SPEC.md](SPEC.md) covering protocol gaps, stripped-down OpenWrt profile, dual USB/Wi-Fi routing, WireGuard, Telegram Bot, and Model Watchdog.

### Changed
- Updated [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) to support `LISTEN_ADDR`, `TIINY_WIFI_IP`, `TIINY_PINNED_MODEL`, `TIINY_PIN_FORCE_RELOAD`, and `TELEGRAM_*` configuration variables.
- Updated [main.go](go-bridge/main.go) to route inference and control-plane requests through `activeDeviceURL()` and start the background monitor/watchdog loop.

## [0.1.0] - 2026-12-07

### Added
- Zero-dependency Python 3 prototype ([bridge.py](bridge.py)), Codex CLI configuration ([codex-config.example.toml](codex-config.example.toml)), and live verification script ([test_bridge.sh](test_bridge.sh)).
- Zero-dependency Go bridge ([go-bridge/main.go](go-bridge/main.go), [go-bridge/go.mod](go-bridge/go.mod)) with `/v1/models` schema normalization, OpenAI error normalization, `/v1/responses` to `/v1/chat/completions` translation (non-streaming and SSE), and multi-protocol routing (`/v1/*`, `/anthropic/*`, `/ollama/*`).
- Tiiny device control-plane routing (`/api/v1/*`, `/manage/auth/*`, `/manage/wifi/*`, `/device.json`, `/health`) with automatic virtual `Host:` header injection via `--device-ip`.
- Service definitions and VPN documentation: [tiiny-bridge.service](go-bridge/tiiny-bridge.service), [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt), and [wireguard-setup.md](go-bridge/wireguard-setup.md).

[Unreleased]: https://github.com/4r04x4t/tiinybridgedevice/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/4r04x4t/tiinybridgedevice/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/4r04x4t/tiinybridgedevice/releases/tag/v0.1.0

