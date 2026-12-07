# Secondary OpenWrt Router (No DHCP, Plugged into Main Router) + Telegram Bot

This setup turns a secondary OpenWrt router into a dedicated **USB-to-LAN + Telegram gateway** on your main router's subnet, with zero DHCP conflicts.

## 1. Physical Wiring and Static LAN IP (OpenWrt)

1. Connect a **LAN** port on the secondary router to a **LAN** port on your main router.
2. Assign a **static IP** to the secondary router inside the main router's subnet (outside the main router's DHCP pool, e.g. `192.168.1.250` if your main router is `192.168.1.1`).

`/etc/config/network`:
```text
config interface 'lan'
    option device 'br-lan'
    option proto 'static'
    option ipaddr '192.168.1.250'
    option netmask '255.255.255.0'
    option gateway '192.168.1.1'
    list dns '192.168.1.1'
```

*(Setting `gateway` and `dns` is required so the Telegram Bot and `--web-tools` can reach the internet through the main router.)*

## 2. Disable DHCP Server on the Secondary Router

`/etc/config/dhcp`:
```text
config dhcp 'lan'
    option interface 'lan'
    option ignore '1'
```
Or disable `dnsmasq` / `odhcpd` completely for a stripped-down router:
```sh
/etc/init.d/dnsmasq disable
/etc/init.d/dnsmasq stop
/etc/init.d/odhcpd disable
/etc/init.d/odhcpd stop
```

## 3. Configure the Tiiny USB Interface

Install the USB networking kernel module (`kmod-usb-net-rndis` or `kmod-usb-net-cdc-ether`), then add the `usb0` interface:

`/etc/config/network`:
```text
config interface 'tiinyusb'
    option device 'usb0'
    option proto 'dhcp'
    option defaultroute '0'
```
*(Important: `option defaultroute '0'` ensures the router's outbound internet traffic stays on the main router `192.168.1.1` instead of routing toward the USB cable.)*

## 4. Enable `tiiny-bridge` + Telegram Bot

In [tiiny-bridge.openwrt](tiiny-bridge.openwrt):
- `LISTEN_ADDR="192.168.1.250:11435"` (or `"0.0.0.0:11435"`)
- `TIINY_DEVICE_IP="<Tiiny USB IP>"`
- `TELEGRAM_BOT_TOKEN="<BotFather token>"`
- `TELEGRAM_ALLOWED_USERS="<your numeric Telegram user ID>"` (required for security — if empty, all users are blocked)

### Why the Built-in Telegram Bot Works Here
- **No port-forwarding needed**: the bot uses outbound HTTPS long polling (`https://api.telegram.org`), so it works even behind double NAT or CGNAT.
- **Telegram commands**:
  - `/status` — Tiiny USB/Wi-Fi reachability and NPU status
  - `/models` — list available models
  - `/usage` — cumulative token usage statistics
  - `/load <model_id>` / `/unload <model_id>` — load or unload a model
  - `/interrupt` — abort stuck NPU inference tasks
  - `/web <query>` — live web search + Tiiny answer
  - `/ask <prompt>` (or plain text) — chat with the active Tiiny model

## 5. Connecting Clients
- **From home LAN:** `http://192.168.1.250:11435/v1` (Codex CLI, DeepSeek harnesses, `curl`, etc.)
- **Remotely:** use WireGuard on your main router (or port-forward UDP `51820` to `192.168.1.250`), or run **Tailscale** directly on the secondary router with zero port-forwarding.
