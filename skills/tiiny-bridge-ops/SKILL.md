---
name: tiiny-bridge-ops
description: Step-by-step playbook to cross-compile, deploy, configure, and troubleshoot tiiny-bridge on stripped-down OpenWrt routers (TL-WR1043ND v1 image, no DHCP, USB + Wi-Fi failover, WireGuard, Tailscale, Telegram Bot, Model Pinning Watchdog). Use when building the MIPS binary or the firmware image, writing install or upgrade steps for the owner, setting init script values or secrets.env, checking /health, or when the bridge, USB link, watchdog or Telegram bot misbehaves on the router.
---

# Tiiny Bridge Router Operations (Step-by-Step)

Router steps (`scp`, `ssh`, `sysupgrade`, `/etc/init.d/...`, `scripts/router-restore.sh --yes`) are for the owner.
An agent writes them down for the owner; it does not run them.
32-bit, memory and image size rules: [mips-router-budget](../../.claude/skills/mips-router-budget/SKILL.md).
Full router guide: [go-bridge/wr1043nd-v1-openwrt-22.03.5.md](../../go-bridge/wr1043nd-v1-openwrt-22.03.5.md).

## 1. Cross-Compile Static Binary for Your Router
Run from `go-bridge/`. For the MIPS router build use Go 1.22 only (a newer Go makes the binary 2 MB larger): `podman run --rm -v "$PWD:/src:Z" -w /src docker.io/library/golang:1.22-alpine sh -c '...'`.
For x86-64 or Raspberry Pi hosts (systemd or OpenWrt), see [docs/other-hardware.md](../../docs/other-hardware.md).


```sh
# MIPS big-endian, softfloat: the repo's real target (TL-WR1043ND v1; same flags as scripts/verify.sh)
CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-mips .

# x86_64 Linux
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o tiiny-bridge-amd64 .

# ARM64 OpenWrt (e.g., Raspberry Pi 4, NanoPi, GL.iNet Flint 2)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o tiiny-bridge-arm64 .

# ARMv7 32-bit OpenWrt
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o tiiny-bridge-armv7 .

# MIPS little-endian OpenWrt (e.g., MT7621 routers)
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-mipsle .
```

Firmware image for the TL-WR1043ND v1 (OpenWrt 22.03.5, `ath79/generic`, bash script; run from the repo root):

```sh
go-bridge/build-openwrt-wr1043nd-v1.sh --help                      # every setting
go-bridge/build-openwrt-wr1043nd-v1.sh --dry-run                   # settings and first-boot script, no download
go-bridge/build-openwrt-wr1043nd-v1.sh --check-image PATH/TO/sysupgrade.bin   # size check only
```

- A full build downloads the ImageBuilder (about 150 MB) into `WORK_DIR`
  (default `go-bridge/openwrt-build`, git-ignored). Run it only when asked.
- The binary is built in `docker.io/library/golang:1.22-alpine` (`GO_IMAGE`);
  `GO_BUILD=host` uses the `go` on PATH.
- The build fails when the image is larger than `FIRMWARE_PARTITION_SIZE`
  (8,192,000 bytes) and warns when less than 512 KiB is left for the overlay.
- Offline tests of the script: `sh scripts/test-build-script.sh`.

## 2. Prepare Stripped-Down OpenWrt Router (No DHCP)
1. **DHCP server:** the image leaves out `dnsmasq` and `odhcpd-ipv6only` (`PACKAGES` in
   the build script) and turns off LAN DHCP on a first install, so there is nothing to disable.
   On another OpenWrt router that ships them, the owner disables both:
   ```sh
   /etc/init.d/dnsmasq disable && /etc/init.d/dnsmasq stop
   /etc/init.d/odhcpd disable && /etc/init.d/odhcpd stop
   ```
2. **Set static LAN IP + gateway + DNS** in `/etc/config/network` (gateway & DNS must point to your main router so Telegram & `--web-tools` reach the internet).
3. **Configure USB interface (`usb0`)** in `/etc/config/network`:
   - USB-net drivers and `ca-bundle` are in the image. On another router: `opkg update && opkg install kmod-usb-net-rndis kmod-usb-net-cdc-ether ca-bundle`
   - Add `tiinyusb` interface with `option proto 'dhcp'` and **`option defaultroute '0'`** (critical: prevents router internet traffic from routing into the USB cable).
   - Note: Tiiny does **not** receive internet over USB; it uses Wi-Fi for its own model downloads/updates/Connectors.

## 3. Install & Start `tiiny-bridge` on OpenWrt
The image already has `/usr/bin/tiiny-bridge` and `/etc/init.d/tiiny-bridge`. On another router:
```sh
scp tiiny-bridge-<arch> root@<router-ip>:/usr/bin/tiiny-bridge
scp go-bridge/tiiny-bridge.openwrt root@<router-ip>:/etc/init.d/tiiny-bridge
ssh root@<router-ip> "chmod +x /usr/bin/tiiny-bridge /etc/init.d/tiiny-bridge && /etc/init.d/tiiny-bridge enable && /etc/init.d/tiiny-bridge start"
```
Settings (not secrets) go in `/etc/init.d/tiiny-bridge`:
- `TIINY_DEVICE_IP` (USB IP of Tiiny, default `172.29.41.121`)
- `TIINY_WIFI_IP` (optional Wi-Fi IP for failover or Wi-Fi-only mode)
- `TIINY_PINNED_MODEL` (e.g. `Qwen/Qwen3-Coder-Next`)
- `TELEGRAM_ALLOWED_USERS` (numeric IDs only) and `TELEGRAM_ADMIN_USERS`
  (the allowed users who may run admin commands; empty = every allowed user)
- `LISTEN_ADDR` (default `127.0.0.1:11435`, loopback only)

Secrets go in `/etc/tiiny-bridge/secrets.env` (mode `0600`, one `NAME="value"` per line),
which the init script loads at start: `BRIDGE_AUTH_TOKEN`, `TELEGRAM_BOT_TOKEN`,
`TELEGRAM_WEBHOOK_SECRET` and the other names listed in
[docs/UPGRADING.md](../../docs/UPGRADING.md#files-on-the-router). Never put a real value in the repo or in a report.

To serve the LAN, set `BRIDGE_AUTH_TOKEN` in `secrets.env` first, then set
`LISTEN_ADDR` (for example `0.0.0.0:11435`). Without the token the init script
refuses a non-loopback `LISTEN_ADDR` and logs `REFUSING TO START OPEN`.
`TIINY_INSECURE_NO_AUTH="true"` skips that refusal (isolated test network only).
`BRIDGE_TAILSCALE_ONLY="true"` binds to the `tailscale0` IP (with `LISTEN_ADDR`'s port) instead of `LISTEN_ADDR`'s host.

**Upgrade:** a `sysupgrade` that keeps settings also keeps the old `/etc/init.d/tiiny-bridge`,
so settings added since then are missing. The owner compares it with the shipped one:
`diff -u /etc/init.d/tiiny-bridge /rom/etc/init.d/tiiny-bridge`
(steps: section 5 of the router guide; read [docs/UPGRADING.md](../../docs/UPGRADING.md) first).

## 4. Health & Troubleshooting Decision Tree
`/health` needs no token. Inspect it first. With the default `LISTEN_ADDR="127.0.0.1:11435"`
only the router itself can reach the bridge, so the owner checks it on the router (over ssh;
the image has `wget` from `uclient-fetch`, no `curl` or `jq`):
```sh
wget -qO- http://127.0.0.1:11435/health
```
After the LAN is served as in section 3, from a PC on the LAN (or over WireGuard/Tailscale):
```sh
curl -s http://<router-ip>:11435/health | jq .
```
Protected routes need the bridge token in a header:
`-H "Authorization: Bearer <BRIDGE_AUTH_TOKEN>"` (a placeholder; never paste a real token into chat or files).

1. **`usb_reachable: false` and `wifi_reachable: false`**
   - Check `ip addr show usb0` on the router; verify USB cable and that Tiiny is powered on (note: Tiiny may not auto-boot after AC power loss).
2. **`active_transport: "wifi"` instead of `"usb"`**
   - USB link dropped; bridge failed over to `--wifi-ip` automatically.
3. **`watchdog.is_loaded: false`**
   - Check `watchdog.last_error`. Ensure `TIINY_PIN_FORCE_RELOAD="true"` so the bridge runs `unload_all` → `start`.
4. **Telegram Bot does not respond**
   - Check `logread | grep tiiny-bridge`. Verify `ca-bundle` is installed, `dns` is configured on `lan`, `TELEGRAM_BOT_TOKEN` is in `secrets.env`, and your numeric user ID is in `TELEGRAM_ALLOWED_USERS` (admin commands: also `TELEGRAM_ADMIN_USERS`, private chat only).
5. **Bridge does not start**
   - `logread | grep tiiny-bridge`: `REFUSING TO START OPEN` means a LAN `LISTEN_ADDR` without `BRIDGE_AUTH_TOKEN` (see section 3).
6. **Hung NPU inference**
   - `curl -X POST -H "Authorization: Bearer <BRIDGE_AUTH_TOKEN>" http://<router-ip>:11435/api/v1/models/interrupt_all` or send `/interrupt` in Telegram.
7. **Restore / rollback router**
   - The owner runs `./scripts/router-restore.sh --mode <factory-reset|stock-openwrt|tplink-stock>`
     (dry-run by default, it only prints the steps; the owner adds `--yes` to execute).
     A factory reset or `sysupgrade -n` cannot be undone. An agent never passes `--yes`;
     it may give the owner the command. See [go-bridge/router-restore.md](../../go-bridge/router-restore.md).
