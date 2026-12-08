# tiiny-bridge (`tiinybridgedevice`)

Lightweight, zero-dependency **Go** local adapter & router gateway (plus Python 3 reference prototype) for **Tiiny AI Pocket Lab**.

Unifies OpenAI (`/v1/models`, `/v1/chat/completions`, `/v1/responses` adapter), Anthropic (`/anthropic/*`), Ollama (`/ollama/*`), and Tiiny device control-plane (`/api/v1/*`, `/manage/auth/*`, `/manage/wifi/*`, `/manage/vault/*`, `/manage/connector/*`) on a single port, designed for **stripped-down OpenWrt routers** (no DHCP, USB + Wi-Fi failover) with optional **WireGuard split-tunnel**, **built-in Telegram Bot**, **Model Pinning Watchdog**, and **router-side Web Tools** (`--web-tools`).

## Documentation
- **[SPEC.md](SPEC.md)** — Full technical specification & architecture
- **[CHANGELOG.md](CHANGELOG.md)** — Keep a Changelog 1.1.0 history
- **[go-bridge/dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md)** — Secondary no-DHCP OpenWrt router setup
- **[go-bridge/direct-pc-lan-and-domains.md](go-bridge/direct-pc-lan-and-domains.md)** — Direct PC-to-Router offline LAN & local domain setup
- **[go-bridge/lan-passthrough.md](go-bridge/lan-passthrough.md)** — L2 switch, L3 USB forwarding & L7 `--lan-passthrough` guide
- **[go-bridge/router-restore.md](go-bridge/router-restore.md)** — Router restore & rollback guide (factory reset, stock OpenWrt, TP-Link stock)
- **[go-bridge/tiinyos-compatibility.md](go-bridge/tiinyos-compatibility.md)** — Native TiinyOS desktop & `tiinyos-linux` compatibility (`--tiinyos-compat`)
- **[go-bridge/tiiny-interfaces.md](go-bridge/tiiny-interfaces.md)** — Observed Tiiny USB (CDC-NCM), `/30` DHCP, `device.json`, and virtual-host interfaces
- **[go-bridge/mcp-setup.md](go-bridge/mcp-setup.md)** — MCP (Model Context Protocol) setup for Antigravity, Cursor & Claude Desktop
- **[go-bridge/wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md)** — TP-Link TL-WR1043ND v1 (OpenWrt 22.03.5 `ath79/generic`) stripped setup
- **[go-bridge/build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh)** — Automated OpenWrt 22.03.5 ImageBuilder script for TL-WR1043ND v1
- **[go-bridge/wireguard-setup.md](go-bridge/wireguard-setup.md)** — Optional WireGuard split-tunnel guide
- **[go-bridge/tailscale-setup.md](go-bridge/tailscale-setup.md)** — Optional Tailscale guide (no port-forwarding required)
- **[tgcloud-bot/README.md](tgcloud-bot/README.md)** — Optional Telegram Serverless (`tgcloud`) bot & Mini App frontend
- **[skills/](skills/)** — Reusable agent skills (`agile-clean-code`, `tiiny-bridge-ops`, `tiiny-token-budget`, `tiiny-client-setup`)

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
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -ldflags="-s -w" -o tiiny-bridge-mipsle .
```

