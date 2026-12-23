# tiiny-bridge (`tiinybridgedevice`)

Lightweight, zero-dependency **Go** local adapter & router gateway for **Tiiny AI Pocket Lab**.

Unifies OpenAI (`/v1/models`, `/v1/chat/completions`, `/v1/responses` adapter), Anthropic (`/anthropic/*`), Ollama (`/ollama/*`), and Tiiny device control-plane (`/api/v1/*`, `/manage/auth/*`, `/manage/wifi/*`, `/manage/vault/*`, `/manage/connector/*`) on a single port, designed for **stripped-down OpenWrt routers** (no DHCP, USB + Wi-Fi failover) with optional **WireGuard split-tunnel**, **built-in Telegram Bot**, **Model Pinning Watchdog**, and **router-side Web Tools** (`--web-tools`).

Per-client `local`, `cloud`, and `auto` modes are controlled through `POST /router/route`, `tiiny-bridge --cli route`, MCP `route_set`, or Telegram `/route`. Every client starts in `local` mode, where nothing is sent to a cloud API: a `claude-*` model is refused there unless a per-client alias maps it to a local model, so set a client to `auto` or `cloud` before it uses the cloud. Cloud API keys come only from bridge secrets; client-supplied OAuth credentials are never forwarded.

**Repository:** [github.com/4r04x4t/tiinybridgedevice](https://github.com/4r04x4t/tiinybridgedevice)

> ❤️ **Support the project:** tiiny-bridge is free to use. If it helps you, a donation keeps the work going. See [Support the project](#support-the-project).

## Documentation
- **[SPEC.md](SPEC.md)** — Full technical specification & architecture
- **[CHANGELOG.md](CHANGELOG.md)** — Keep a Changelog 1.1.0 history
- **[docs/CONFIGURATION.md](docs/CONFIGURATION.md)** — Single flag/environment reference
- **[docs/pc-setup.md](docs/pc-setup.md)** — Use tiiny-bridge on a Linux PC: one-command install (`scripts/install-pc.sh`), CLI, MCP, clients, bridge on the PC
- **[docs/UPGRADING.md](docs/UPGRADING.md)** — Behaviour changes to check before upgrading a running bridge
- **[docs/TRANSLATING.md](docs/TRANSLATING.md)** — How to add an interface language
- **[docs/tasks/BUDGET.md](docs/tasks/BUDGET.md)** — Reproducible MIPS/RSS/stream/goroutine budget
- **[go-bridge/dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md)** — Secondary no-DHCP OpenWrt router setup
- **[docs/local-only.md](docs/local-only.md)** — One-computer Linux build and manager (`tiiny-bridge-local`, no router)
- **[go-bridge/direct-pc-lan-and-domains.md](go-bridge/direct-pc-lan-and-domains.md)** — Direct PC-to-Router offline LAN & local domain setup
- **[go-bridge/lan-passthrough.md](go-bridge/lan-passthrough.md)** — L2 switch, L3 USB forwarding & L7 `--lan-passthrough` guide
- **[go-bridge/router-restore.md](go-bridge/router-restore.md)** — Router restore & rollback guide (factory reset, stock OpenWrt, TP-Link stock)
- **[go-bridge/tiinyos-compatibility.md](go-bridge/tiinyos-compatibility.md)** — Native TiinyOS desktop & `tiinyos-linux` compatibility (`--tiinyos-compat`)
- **[go-bridge/tiiny-interfaces.md](go-bridge/tiiny-interfaces.md)** — Observed Tiiny USB (CDC-NCM), `/30` DHCP, `device.json`, and virtual-host interfaces
- **[go-bridge/mcp-setup.md](go-bridge/mcp-setup.md)** — MCP (Model Context Protocol) setup for Antigravity, Cursor & Claude Desktop
- **[docs/hf-models-openwebui.md](docs/hf-models-openwebui.md)** — HuggingFace (`hf.co/`) models through the Tiiny's OpenWebUI: account setup, pull, use (incl. MCP), errors
- **[docs/field-notes.md](docs/field-notes.md)** — What live use on the router and the Tiiny showed: router speed, device-only bugs, offline HF pulls, hf.co vs NPU models, MCP, release checks
- **[docs/with-and-without-bridge.md](docs/with-and-without-bridge.md)** — What the Tiiny offers on its own, what tiiny-bridge adds, what it costs, and which setup to choose
- **[docs/HANDOFF.md](docs/HANDOFF.md)** — Continuing the project elsewhere: state, rules, how-to recipes, open work and a ready-to-paste prompt
- **[go-bridge/wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md)** — TP-Link TL-WR1043ND v1 (OpenWrt 22.03.5 `ath79/generic`) stripped setup
- **[docs/other-hardware.md](docs/other-hardware.md)** — Running the bridge on other hardware: x86-64 (Linux or OpenWrt), Raspberry Pi, other OpenWrt routers
- **[go-bridge/build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh)** — Automated OpenWrt 22.03.5 ImageBuilder script for TL-WR1043ND v1
- **[go-bridge/wireguard-setup.md](go-bridge/wireguard-setup.md)** — Optional WireGuard split-tunnel guide
- **[go-bridge/tailscale-setup.md](go-bridge/tailscale-setup.md)** — Optional Tailscale guide (no port-forwarding required)
- **[tgcloud-bot/README.md](tgcloud-bot/README.md)** — Optional Telegram Serverless (`tgcloud`) bot & Mini App frontend
- **[skills/](skills/)** — Reusable agent skills (`agile-clean-code`, `tiiny-bridge-ops`, `tiiny-client-setup`, `tiiny-local-delegate`, `tiiny-token-budget`)
- **[.claude/skills/](.claude/skills/)** — Claude Code project skills for working on this repository: `tiiny-token-saver`, `verify-gate`, `commit-change`, `integrate-branches`, `go-bridge-tests`, `mips-router-budget`, `webui-change`, `add-setting`, `add-route`, `add-telegram-command`, `add-mcp-tool`

## Capabilities

| Surface | Included behavior |
|---|---|
| Protocols | OpenAI, Responses translation, Anthropic, Ollama, uploads, ASR, TTS, image generation, embeddings, and reranking |
| Routing | Per-client `local`, `cloud`, and `auto` modes, WebUI segmented controls, aliases, TTL expiry, `cloud=true` scopes, budgets, fallback models, and `X-Tiiny-Served-By` |
| Agents & tools | MCP read-only and admin-gated side-effect tools, local PC tools, built-in agents, A2A tasks, and router-side web tools |
| Router control | USB/Wi-Fi failover, watchdogs, circuit breakers, health probes, Wi-Fi, VPN, DynDNS, TLS, firmware restore, and private OpenWebUI administration |
| Integrations | Remote CLI, scoped client tokens, TiinyOS relay, Telegram polling/webhook, detached replies, and serverless Mini App support |
| Quality | OpenAI error normalization, auth throttling, SSRF defenses, streaming uploads, bounded state, 65%+ Go coverage, and a machine-checkable verify gate |

## Prebuilt Releases & Quick Build (Go)
Prebuilt static binaries (`amd64`, `arm64`, `armv7`, `mips`, `mips-upx`, `mipsle`, `mipsle-upx`) are published under **GitHub Releases** (`v0.2.0+`).

To build from source:
```bash
cd go-bridge
CGO_ENABLED=0 go build -ldflags="-s -w" -o tiiny-bridge .
```

Cross-compile for OpenWrt routers:
```bash
# ARM64
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o tiiny-bridge-arm64 .
# ARMv7
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o tiiny-bridge-armv7 .
# MIPS (e.g. MT7621)
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-mipsle .
```

## Support the project

tiiny-bridge is developed in free time. If it is useful to you, a donation to one of these addresses helps keep it going. Double-check the address after pasting, and send only the asset of that network:

| Network | Address |
|---|---|
| Solana | `An7eoFNzfVwudvHJNte8pB2xRh85uP4CN18zERVNWAWj` |
| Bitcoin (Native SegWit) | `bc1q6syess8m43gsw8zlykkvuvcg0qhxv8dmtvjehm` |
| Bitcoin (Taproot) | `bc1pfwmanxzpa3d52trthxxvd70m9dmguwt09tzcwufdwptgjr23nevq6g7l9g` |
| Ethereum / BNB / Polygon / ERC-20 (EVM) | `0x23B12da9f4a224e7Fad4CCa5B17Bb450F3d4ABC4` |

Source code and releases: [github.com/4r04x4t/tiinybridgedevice](https://github.com/4r04x4t/tiinybridgedevice).
