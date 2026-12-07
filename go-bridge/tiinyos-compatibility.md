# TiinyOS Desktop & `tiinyos-linux` Compatibility (`--tiinyos-compat`)

`tiiny-bridge` can relay the full discovery, HTTP, SSE, WebSocket, and firmware-upgrade protocol used by the official **TiinyOS** desktop app (Windows / macOS) and [`maci0/tiinyos-linux`](https://github.com/maci0/tiinyos-linux).

## How TiinyOS Discovers and Talks to a Tiiny Box
1. **Discovery (`UDP 39217`):** `pcsvr` broadcasts `GADGET_DISCOVER_V1` on UDP `39217` every second and records the **IPv4 source address** of the reply.
2. **Metadata (`TCP 39218`):** `pcsvr` fetches `GET http://<ip>:39218/device.json` (which may also return `preferred_usb_metadata_url`).
3. **Virtual Hosts & WebSockets (`TCP 80`):** Desktop requests across 18 virtual hostnames (`api.tiiny`, `kb.api.tiiny`, `openai.api.tiiny`, `anthropic.api.tiiny`, `ollama.api.tiiny`, `p8800.api.tiiny`, etc.) — including live WebSocket streams for NPU load and running models — go to TCP port `80`.
4. **Box OS Upgrades (`TCP 5555`):** Firmware upgrade traffic (`Host: upgrade.api.tiiny:5555`) uses TCP port `5555`.

## Enabling `--tiinyos-compat` on the Stripped OpenWrt Router

1. **Ensure TCP port `80` is free on the router** (stop/disable LuCI `uhttpd`, which is already disabled in the stripped OpenWrt profile):
   ```sh
   /etc/init.d/uhttpd disable && /etc/init.d/uhttpd stop
   ```
2. **Enable in [tiiny-bridge.openwrt](tiiny-bridge.openwrt):**
   ```sh
   TIINY_DEVICE_IP="172.29.41.121"
   TIINYOS_COMPAT="true"
   ```
   Restart the service: `/etc/init.d/tiiny-bridge restart`.
3. **Optional — pre-configure `/etc/hosts` on Linux (`--tiinyos-hosts`):**
   ```sh
   sudo ./scripts/setup-direct-lan-pc.sh --router-ip 192.168.1.250 --tiinyos-hosts --apply-hosts
   ```
   When `/etc/hosts` already maps `openai.api.tiiny`, `anthropic.api.tiiny`, and `ollama.api.tiiny` to the router IP, `tiinyos-linux` leaves them untouched and external tools (OpenCode, Goose, KiloCode) work directly against port `80` on the router.

## Remote VPN & Security Notes
- **LAN & Direct PC-to-Router Ethernet:** UDP broadcast discovery on `39217` works automatically on the same L2 subnet.
- **Over WireGuard / Tailscale (L3 VPN):** L3 VPN tunnels do not forward `255.255.255.255:39217` broadcasts. For remote `tiinyos-linux` over VPN, advertise the USB subnet (`tailscale up --advertise-routes=172.29.41.0/24` or add `172.29.41.0/24` to WireGuard `AllowedIPs`) or use the bridge's `:11435` APIs.
- **Security:** `--tiinyos-compat` forwards ports `39217`, `39218`, `80`, and `5555` transparently without `BRIDGE_AUTH_TOKEN` because TiinyOS handles box authentication directly. Enable it only on trusted LANs or behind a firewall.

