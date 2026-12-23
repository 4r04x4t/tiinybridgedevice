# Running tiiny-bridge on other hardware

The main guide targets the TP-Link TL-WR1043ND v1 ([router guide](../go-bridge/wr1043nd-v1-openwrt-22.03.5.md)). This page is for everyone else: an x86-64 mini PC or VM (plain Linux or OpenWrt x86-64), a Raspberry Pi (Raspberry Pi OS / Debian, or OpenWrt on the Pi), or another OpenWrt router.

The job of the host is the same everywhere: it sits between your LAN and the Tiiny, which is plugged into the host by USB (a USB network gadget that shows up as `usb0` or an `enx...` interface with a `/30` address) and/or reachable over Wi-Fi. How the Tiiny shows up on USB, its addresses and the kernel drivers it needs are in [tiiny-interfaces.md](../go-bridge/tiiny-interfaces.md) and [tiiny-discovery.md](../go-bridge/tiiny-discovery.md). Settings and environment variables are in [CONFIGURATION.md](CONFIGURATION.md).

## 1. Choosing a host

| Host | Go target | Release asset | Notes |
|---|---|---|---|
| x86-64 mini PC, server, VM (Linux or OpenWrt x86-64) | `GOARCH=amd64` | `tiiny-bridge-linux-amd64` | A VM needs the Tiiny's USB device passed through to it (USB passthrough), or Wi-Fi only. |
| Raspberry Pi 3 / 4 / 5 with a 64-bit OS | `GOARCH=arm64` | `tiiny-bridge-linux-arm64` | Use the 64-bit Raspberry Pi OS / Debian or OpenWrt `bcm27xx/bcm2710`, `bcm2711`, `bcm2712`. |
| Raspberry Pi 2, Pi Zero 2 W, or a Pi 3/4 on a 32-bit OS | `GOARCH=arm GOARM=7` | `tiiny-bridge-linux-armv7` | The Zero 2 W can also run a 64-bit OS and the `arm64` binary. |
| Raspberry Pi Zero / Zero W / Pi 1 | `GOARCH=arm GOARM=6` | `tiiny-bridge-linux-armv6` | 512 MB RAM or less: see the memory note in section 3. |
| Other OpenWrt routers | `mipsle` (e.g. MT7621) or `mips` (e.g. ath79) with `GOMIPS=softfloat`; `arm`/`arm64` for ARM routers | `tiiny-bridge-linux-mipsle-softfloat`, `tiiny-bridge-linux-mips-softfloat` | Follow the [router guide](../go-bridge/wr1043nd-v1-openwrt-22.03.5.md) and [docs/tasks/BUDGET.md](tasks/BUDGET.md) when the router has 64 MB RAM or less. |

What every host needs:

- **A USB host port** for the Tiiny's USB link (a USB-A port, or USB-C/OTG in host mode). The Pi Zero's single data port works with an OTG adapter, but then it has no wired LAN; use its Wi-Fi for the LAN side. Without USB, the bridge can reach the Tiiny over Wi-Fi only (`--wifi-ip` / `TIINY_WIFI_IP`).
- **The CDC-NCM driver** (`cdc_ncm`). Desktop distributions and Raspberry Pi OS ship it; on OpenWrt it is `kmod-usb-net-cdc-ncm` (section 4). The Tiiny's USB function is CDC-NCM; `cdc_ether` and `rndis_host` alone do not bind it ([tiiny-interfaces.md](../go-bridge/tiiny-interfaces.md)).
- **RAM:** the stripped binary is 9 to 10 MB and normal use needs a few MB of heap on top. Any host with 256 MB or more is comfortable; the careful tuning in [BUDGET.md](tasks/BUDGET.md) is for the 32 MB TL-WR1043ND.
- **Network:** a LAN interface (Ethernet or Wi-Fi) for your clients, plus the USB link to the Tiiny.

## 2. Get the binary

### From a GitHub release

Download the asset for your host (table above) and `SHA256SUMS` from the same release, and check the checksum before you install it:

```sh
sha256sum --ignore-missing -c SHA256SUMS     # must print "tiiny-bridge-linux-<arch>: OK"
```

On OpenWrt (BusyBox), compare `sha256sum tiiny-bridge-linux-<arch>` with the matching line of `SHA256SUMS` by eye.

### Build it yourself

The bridge is stdlib-only Go; any Go 1.22 toolchain cross-compiles it without CGO. From the repository root, with the same container the gate uses (`podman` or `docker`):

```sh
podman run --rm -v "$PWD/go-bridge:/src:Z" -w /src docker.io/library/golang:1.22-alpine \
  sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o tiiny-bridge-linux-arm64 .'
```

Or with a local Go, inside `go-bridge/`:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64          go build -ldflags="-s -w" -o tiiny-bridge-linux-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64          go build -ldflags="-s -w" -o tiiny-bridge-linux-arm64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7    go build -ldflags="-s -w" -o tiiny-bridge-linux-armv7 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6    go build -ldflags="-s -w" -o tiiny-bridge-linux-armv6 .
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-linux-mipsle-softfloat .
CGO_ENABLED=0 GOOS=linux GOARCH=mips   GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-linux-mips-softfloat .
```

`-ldflags="-s -w"` strips the symbol tables. `-gcflags=-l` (no inlining) is only used for the MIPS router builds, where it keeps the code smaller ([BUDGET.md](tasks/BUDGET.md)). The MIPS builds leave out the PC-only parts (the `--cli` commands, local mode hook and local PC tools); the amd64 and ARM builds include them.

Measured on 2026-12-10 with Go 1.22 (golang:1.22-alpine), stripped: `amd64` 9,535,640 bytes, `arm64` 9,109,656 bytes, `mips` softfloat 9,765,047 bytes.

## 3. Plain Linux with systemd (Debian, Ubuntu, Raspberry Pi OS)

### Install the binary and a service user

```sh
sudo install -m 0755 tiiny-bridge-linux-<arch> /usr/local/bin/tiiny-bridge
sudo useradd --system --no-create-home --shell /usr/sbin/nologin tiiny-bridge
sudo install -d -o tiiny-bridge -g tiiny-bridge -m 0700 /etc/tiiny-bridge
```

The bridge keeps its secrets and state under the fixed path `/etc/tiiny-bridge` (`secrets.env`, `state/`, the `--tls-auto` certificate), so that directory must belong to the user the service runs as. The port 11435 needs no root. The OpenWrt router functions of the WebUI and Telegram (Wi-Fi, WireGuard, firmware, `uci`) do not work on a plain Linux host; everything about the Tiiny, the APIs, MCP, agents and the CLI does.

### Secrets file

Create `/etc/tiiny-bridge/secrets.env` with `KEY=value` lines and mode 0600. It is the same file the WebUI writes secrets to, so point the service at it:

```sh
sudo install -o tiiny-bridge -g tiiny-bridge -m 0600 /dev/null /etc/tiiny-bridge/secrets.env
sudoedit /etc/tiiny-bridge/secrets.env
```

```sh
# /etc/tiiny-bridge/secrets.env (placeholders; generate your own, e.g. openssl rand -hex 32)
BRIDGE_AUTH_TOKEN=<long-random-admin-token>
BRIDGE_LISTEN=0.0.0.0:11435
TIINY_DEVICE_IP=<tiiny-usb-ip>
```

Never commit this file or paste it anywhere. `BRIDGE_AUTH_TOKEN` must be set before `BRIDGE_LISTEN` names a non-loopback address: the bridge refuses to listen on the LAN without it. Other settings (`TIINY_PINNED_MODEL`, `TIINY_WEB_TOOLS`, `TELEGRAM_*`, ...) go into the same file or into the unit; see [CONFIGURATION.md](CONFIGURATION.md). Settings the WebUI writes into `/etc/init.d/tiiny-bridge` on OpenWrt (listed at the top of CONFIGURATION.md) are not persisted on a systemd host: put them into `secrets.env` yourself.

### systemd unit

Start from [go-bridge/tiiny-bridge.service](../go-bridge/tiiny-bridge.service) and add the user and the secrets file. Save it as `/etc/systemd/system/tiiny-bridge.service`:

```ini
[Unit]
Description=Tiiny Local Bridge (Go USB-to-Network Gateway)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=tiiny-bridge
Group=tiiny-bridge
ExecStart=/usr/local/bin/tiiny-bridge \
  --openai-upstream http://openai.api.tiiny/v1
EnvironmentFile=-/etc/tiiny-bridge.env
EnvironmentFile=-/etc/tiiny-bridge/secrets.env
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

The shipped unit reads `/etc/tiiny-bridge.env` only; the second `EnvironmentFile` line makes the WebUI-saved secrets apply after a restart too. Add `--debug` to `ExecStart` while you set it up. `--tiinyos-compat` (TiinyOS desktop relay) binds TCP port 80 and is not covered here.

**Memory tuning:** do not copy `GOMEMLIMIT=14MiB` / `GOGC=400` from the OpenWrt init script, and do not copy the router's body caps (`TIINY_MAX_BODY_BYTES=1048576`, `TIINY_MAX_CONTEXT_CHARS`, `TIINY_MAX_OUTPUT_TOKENS`). They exist because the TL-WR1043ND has about 8 MB of RAM free and re-reads code pages from SquashFS ([BUDGET.md](tasks/BUDGET.md), "Go GC tuning on the router"). On a host with 512 MB of RAM or more, leave `GOMEMLIMIT` and `GOGC` unset (Go's defaults) and keep the default 4 MiB body cap. On a Pi Zero / Pi 1 with other services, `GOMEMLIMIT=64MiB` in `secrets.env` is a reasonable backstop.

### The Tiiny's USB interface

Plug in the Tiiny and find its interface: `ip -br link` shows `usb0` or `enx<mac>` (predictable names), and `lsusb -t` shows `Driver=cdc_ncm` for it. The Tiiny runs a DHCP server on the `/30` link and hands the host the other address ([tiiny-interfaces.md](../go-bridge/tiiny-interfaces.md)).

Take the address by DHCP but **never a default route or DNS from it**: the Tiiny is not an internet gateway, and a default route through the USB link would send the host's own traffic (updates, Telegram, cloud APIs, web tools) into the Tiiny. This is the same rule as `option defaultroute '0'` in the [router guide](../go-bridge/wr1043nd-v1-openwrt-22.03.5.md).

NetworkManager (Raspberry Pi OS Bookworm, Ubuntu desktop):

```sh
sudo nmcli connection add type ethernet ifname <tiiny-if> con-name tiiny-usb \
  ipv4.method auto ipv4.never-default yes ipv4.ignore-auto-dns yes ipv6.method ignore
sudo nmcli connection up tiiny-usb
```

systemd-networkd (`/etc/systemd/network/50-tiiny-usb.network`):

```ini
[Match]
Name=usb0 enx*

[Network]
DHCP=ipv4
IPv6AcceptRA=no

[DHCPv4]
UseGateway=no
UseDNS=no
```

Only use `enx*` when no other USB Ethernet adapter is attached; otherwise match the exact name. Check with `ip -4 addr show <tiiny-if>` and `ip route` (no `default` via the USB interface). The Tiiny's address is the other host of the `/30`; put it in `TIINY_DEVICE_IP`. If you leave it empty, the bridge looks for a `/30` peer on interfaces named `usb*`, `rndis*`, `enx*` or `eth1` and sends a UDP discovery broadcast (port 39217).

### First start and checks

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now tiiny-bridge
journalctl -u tiiny-bridge -f
curl -s http://127.0.0.1:11435/health
```

`/health` is public and reports whether the USB and Wi-Fi links reach the Tiiny. Then open `http://<host-ip>:11435/` from the LAN and sign in with the admin token.

### Firewall

Open only TCP 11435, and only to your LAN, e.g. with ufw: `sudo ufw allow from 192.168.1.0/24 to any port 11435 proto tcp`. Do not forward the port from the internet; for remote access use [Tailscale](../go-bridge/tailscale-setup.md) or [WireGuard](../go-bridge/wireguard-setup.md). A host firewall that drops traffic on the USB interface also breaks the bridge's link to the Tiiny: allow the USB interface (e.g. `ufw allow in on <tiiny-if>`).

The host does not need to route between the LAN and the Tiiny (leave `net.ipv4.ip_forward` as it is): the bridge proxies at the HTTP level. For the LAN layouts (direct PC link, local domains, a second no-DHCP router) see [direct-pc-lan-and-domains.md](../go-bridge/direct-pc-lan-and-domains.md) and [dumb-ap-router-setup.md](../go-bridge/dumb-ap-router-setup.md).

## 4. OpenWrt on x86-64 or Raspberry Pi

Here the bridge runs as on the router, with the OpenWrt init script, so the WebUI settings and the router functions work.

1. Packages (OpenWrt 23.05/24.10 `opkg`; OpenWrt 25 uses `apk add` with the same names). These are the USB-net and CA packages the TL-WR1043ND build script installs:
   ```sh
   opkg update
   opkg install kmod-usb-net-cdc-ncm kmod-usb-net-cdc-ether kmod-usb-net-rndis ca-bundle
   ```
   The x86-64 and `bcm27xx` images already contain the USB host controller drivers; check with `ls /sys/class/net` after plugging in the Tiiny.
2. Binary, init script and secrets:
   ```sh
   # copy the binary to /usr/bin/tiiny-bridge and the init script from go-bridge/tiiny-bridge.openwrt
   chmod 0755 /usr/bin/tiiny-bridge
   cp tiiny-bridge.openwrt /etc/init.d/tiiny-bridge && chmod 0755 /etc/init.d/tiiny-bridge
   mkdir -p /etc/tiiny-bridge && chmod 0700 /etc/tiiny-bridge
   touch /etc/tiiny-bridge/secrets.env && chmod 0600 /etc/tiiny-bridge/secrets.env
   ```
   Put `BRIDGE_AUTH_TOKEN=<long-random-admin-token>` (and other secrets) into `secrets.env`. Settings are the `KEY="value"` lines at the top of [/etc/init.d/tiiny-bridge](../go-bridge/tiiny-bridge.openwrt); set `LISTEN_ADDR` to `0.0.0.0:11435` (or the LAN IP) only after the token is set, the script refuses to start otherwise. Set `TIINY_DEVICE_IP` to the Tiiny's USB address.
3. Memory tuning: the script exports `GOMEMLIMIT=14MiB GOGC=400` and sets `TIINY_MAX_BODY_BYTES="1048576"`, `TIINY_MAX_OUTPUT_TOKENS="4096"`, `TIINY_MAX_CONTEXT_CHARS="48000"` for the 32 MB router. On an x86-64 box or a Pi, remove the `procd_append_param env "GOMEMLIMIT=14MiB" "GOGC=400"` line (or raise the values) and empty those three caps if you want the defaults. Keep that edit when you update the init script later.
4. The Tiiny's USB interface in `/etc/config/network`, without a default route (same as the [router guide](../go-bridge/wr1043nd-v1-openwrt-22.03.5.md), section 3; use the name `ip link` shows, `usb0` on OpenWrt):
   ```text
   config interface 'tiinyusb'
       option device 'usb0'
       option proto 'dhcp'
       option defaultroute '0'
       option peerdns '0'
   ```
   Put `tiinyusb` in a firewall zone that accepts input and output (or the `lan` zone), then `/etc/init.d/network restart`.
5. Enable and check:
   ```sh
   /etc/init.d/tiiny-bridge enable && /etc/init.d/tiiny-bridge start
   logread -e tiiny-bridge
   wget -qO- http://127.0.0.1:11435/health
   ```
6. Keep the files across a sysupgrade. The binary is not in the image, so list it too; add these lines to `/etc/sysupgrade.conf`:
   ```text
   /usr/bin/tiiny-bridge
   /etc/init.d/tiiny-bridge
   /etc/tiiny-bridge
   ```
   Re-run `/etc/init.d/tiiny-bridge enable` and the package installs after a sysupgrade if your image does not include them.

The TL-WR1043ND image builder ([build-openwrt-wr1043nd-v1.sh](../go-bridge/build-openwrt-wr1043nd-v1.sh)) does not apply to these targets: it hard-codes the `ath79/generic` profile, the MIPS binary and that router's flash size. You can follow the same idea with the OpenWrt ImageBuilder for `x86/64` or `bcm27xx/*` (embed `/usr/bin/tiiny-bridge`, the init script and the packages above through `FILES=` and `PACKAGES=`), but that is not tested here; see the OpenWrt ImageBuilder documentation. Do not use the WebUI's firmware upgrade or restore functions on these hosts; they are built around the TL-WR1043ND images ([router-restore.md](../go-bridge/router-restore.md)).

## 5. Docker / Podman

Not covered. There is no container image in this repository, and the bridge has to see the host's USB network interface, bind the LAN address and keep `/etc/tiiny-bridge`, so a container gains little over the systemd unit above.

## 6. Clients

Clients do not care what hardware the bridge runs on: point them at `http://<host-ip>:11435`. See PC setup ([docs/pc-setup.md](pc-setup.md): the PC CLI and `--cli mcp-sync` for Claude Code) and [go-bridge/mcp-setup.md](../go-bridge/mcp-setup.md) for MCP clients. On an amd64 or ARM host the same binary also contains the `--cli` commands, so you can run them on the bridge host itself.

## 7. Troubleshooting

| Symptom | Check |
|---|---|
| No `usb0` / `enx...` after plugging in the Tiiny | `dmesg | tail` and `lsusb -t`: the interface needs `cdc_ncm` (OpenWrt: `kmod-usb-net-cdc-ncm`). On a Pi, use a good power supply; the Tiiny is self-powered but a weak Pi supply resets the USB bus. On a VM, pass the USB device through. |
| Interface exists but has no IPv4 address | DHCP client not running on it (NetworkManager profile not active, `.network` file not matching the name). `ip -4 addr show <tiiny-if>`. |
| Host lost internet after plugging in the Tiiny | A default route or DNS came from the USB DHCP lease: `ip route`, `resolvectl status`. Apply `ipv4.never-default yes` / `UseGateway=no` / `option defaultroute '0'` (section 3 or 4). |
| `/health` says USB unreachable | `TIINY_DEVICE_IP` is not the other host of the `/30` (the old default `172.29.41.121` may not match your device); see [tiiny-interfaces.md](../go-bridge/tiiny-interfaces.md). A host firewall that drops input on the USB interface also causes this. |
| Service exits at start with a message about `BRIDGE_AUTH_TOKEN` | A non-loopback `BRIDGE_LISTEN` / `LISTEN_ADDR` without a token. Set the token in `secrets.env`. |
| WebUI setting or secret "not saved" on a systemd host | `/etc/tiiny-bridge` must be owned by the service user, and the unit must read `/etc/tiiny-bridge/secrets.env`. Settings the WebUI stores in the OpenWrt init script do not exist on systemd; set them in `secrets.env`. |
| `exec format error` | Wrong binary for the CPU: `uname -m` (`x86_64` amd64, `aarch64` arm64, `armv7l` armv7, `armv6l` armv6). A 32-bit Raspberry Pi OS on a Pi 4 needs `armv7`. |
| Wi-Fi works, USB does not (or the other way round) | The bridge fails over between the links; see the decision tree in [skills/tiiny-bridge-ops/SKILL.md](../skills/tiiny-bridge-ops/SKILL.md). |
