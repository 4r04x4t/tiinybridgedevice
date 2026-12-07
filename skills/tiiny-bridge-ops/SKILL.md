---
name: tiiny-bridge-ops
description: Deploy, configure, and troubleshoot tiiny-bridge on stripped-down OpenWrt routers (no DHCP, USB + Wi-Fi failover, WireGuard, Tailscale, Telegram Bot, and Model Pinning Watchdog). Use when setting up or debugging a Tiiny router gateway.
---

# Tiiny Bridge Router Operations

## 1. Cross-Compile Static Binary
Build with `CGO_ENABLED=0` and stripped symbols (`-ldflags="-s -w"`) so it runs on minimal OpenWrt routers without runtime dependencies:
- `GOARCH=arm64` for 64-bit ARM routers
- `GOARCH=arm GOARM=7` for 32-bit ARM routers
- `GOARCH=mipsle GOMIPS=softfloat` for MIPS routers (e.g. MT7621)

## 2. Verify Live Router Health
Always check `/health` first:
- `active_transport`: `"usb"` (primary) or `"wifi"` (failover)
- `usb_reachable` / `wifi_reachable`: connectivity status to Tiiny
- `tailscale_ip`: populated if `tailscale0` is active
- `watchdog`: `pinned_model`, `is_loaded`, `recoveries`, `last_error`

## 3. Common Failure Modes & Fixes
- **Router cannot reach Telegram / web tools**: Verify `lan` has `gateway` and `dns` pointing to the main router, and `tiinyusb` (`usb0`) has `option defaultroute '0'`.
- **Model dropped from NPU**: Enable `--pinned-model <model_id>` and `--pin-force-reload` so the watchdog runs `unload_all` -> `start` automatically.
- **Hung NPU inference**: Call `POST /api/v1/models/interrupt_all` or send `/interrupt` in Telegram.
- **Model still loading (`529`)**: `tiiny-bridge` automatically retries `529` responses up to 3 times using `Retry-After`.
