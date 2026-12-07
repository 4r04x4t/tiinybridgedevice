---
name: tiiny-bridge-ops
description: Step-by-step playbook to cross-compile, deploy, configure, and troubleshoot tiiny-bridge on stripped-down OpenWrt routers (no DHCP, USB + Wi-Fi failover, WireGuard, Tailscale, Telegram Bot, and Model Pinning Watchdog).
---

# Tiiny Bridge Router Operations (Step-by-Step)

## 1. Cross-Compile Static Binary for Your Router
Run from `go-bridge/` (using local `go` or `podman run --rm -v "$PWD:/src:Z" -w /src docker.io/library/golang:1.22-alpine sh -c '...'`):

```sh
# x86_64 Linux
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o tiiny-bridge-amd64 .

# ARM64 OpenWrt (e.g., Raspberry Pi 4, NanoPi, GL.iNet Flint 2)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o tiiny-bridge-arm64 .

# ARMv7 32-bit OpenWrt
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o tiiny-bridge-armv7 .

# MIPS little-endian OpenWrt (e.g., MT7621 routers)
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -ldflags="-s -w" -o tiiny-bridge-mipsle .
```

## 2. Prepare Stripped-Down OpenWrt Router (No DHCP)
1. **Disable DHCP server** so it never conflicts with your main router:
   ```sh
   /etc/init.d/dnsmasq disable && /etc/init.d/dnsmasq stop
   /etc/init.d/odhcpd disable && /etc/init.d/odhcpd stop
   ```
2. **Set static LAN IP + gateway + DNS** in `/etc/config/network` (gateway & DNS must point to your main router so Telegram & `--web-tools` reach the internet).
3. **Configure USB interface (`usb0`)** in `/etc/config/network`:
   - Install USB-net driver: `opkg update && opkg install kmod-usb-net-rndis kmod-usb-net-cdc-ether ca-bundle`
   - Add `tiinyusb` interface with `option proto 'dhcp'` and **`option defaultroute '0'`** (critical: prevents router internet traffic from routing into the USB cable).
   - Note: Tiiny does **not** receive internet over USB; it uses Wi-Fi for its own model downloads/updates/Connectors.

## 3. Install & Start `tiiny-bridge` on OpenWrt
```sh
scp tiiny-bridge-<arch> root@<router-ip>:/usr/bin/tiiny-bridge
scp go-bridge/tiiny-bridge.openwrt root@<router-ip>:/etc/init.d/tiiny-bridge
ssh root@<router-ip> "chmod +x /usr/bin/tiiny-bridge /etc/init.d/tiiny-bridge && /etc/init.d/tiiny-bridge enable && /etc/init.d/tiiny-bridge start"
```
Edit `/etc/init.d/tiiny-bridge` before starting to set:
- `TIINY_DEVICE_IP` (USB IP of Tiiny)
- `TIINY_WIFI_IP` (optional Wi-Fi IP for failover or Wi-Fi-only mode)
- `TIINY_PINNED_MODEL` (e.g. `Qwen/Qwen3-Coder-Next`)
- `TELEGRAM_BOT_TOKEN` & `TELEGRAM_ALLOWED_USERS` (numeric IDs only)

## 4. Health & Troubleshooting Decision Tree
Always inspect `curl -s http://<router-ip>:11435/health | jq .` first:

1. **`usb_reachable: false` and `wifi_reachable: false`**
   - Check `ip addr show usb0` on the router; verify USB cable and that Tiiny is powered on (note: Tiiny may not auto-boot after AC power loss).
2. **`active_transport: "wifi"` instead of `"usb"`**
   - USB link dropped; bridge failed over to `--wifi-ip` automatically.
3. **`watchdog.is_loaded: false`**
   - Check `watchdog.last_error`. Ensure `TIINY_PIN_FORCE_RELOAD="true"` so the bridge runs `unload_all` → `start`.
4. **Telegram Bot does not respond**
   - Check `logread | grep tiiny-bridge`. Verify `ca-bundle` is installed, `dns` is configured on `lan`, and your numeric user ID is in `TELEGRAM_ALLOWED_USERS`.
5. **Hung NPU inference**
   - Run `curl -X POST http://<router-ip>:11435/api/v1/models/interrupt_all` or send `/interrupt` in Telegram.
6. **Restore / rollback router**
   - Use `./scripts/router-restore.sh --mode <factory-reset|stock-openwrt|tplink-stock>` (dry-run by default; pass `--yes` to execute) and see [go-bridge/router-restore.md](../../go-bridge/router-restore.md).
