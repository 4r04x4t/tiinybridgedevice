# Direct PC-to-Router Offline LAN Mode & Local Domains

## 1. Direct PC-to-Router Ethernet Mode (No Main Router / No Internet)

Plug an Ethernet cable directly between any **LAN** port on the OpenWrt router and your PC's Ethernet port, with Tiiny connected to the router via USB-C.

1. **On the router** (`/etc/config/network` and [tiiny-bridge.openwrt](tiiny-bridge.openwrt)):
   - Keep `lan` static at `192.168.1.250/24` with DHCP disabled (`option ignore '1'`).
   - Set `BRIDGE_OFFLINE="true"` (or pass `--offline`) so outbound Telegram polling and `--web-tools` stay disabled cleanly with zero network errors.
2. **On your Linux PC** (using [setup-direct-lan-pc.sh](../scripts/setup-direct-lan-pc.sh)):
   ```sh
   # Preview commands and hosts entries
   ./scripts/setup-direct-lan-pc.sh --iface eth0

   # Apply static IP and /etc/hosts aliases
   sudo ./scripts/setup-direct-lan-pc.sh --iface eth0 --apply-net --apply-hosts
   ```
3. **Verify offline connectivity:**
   ```sh
   curl -s http://192.168.1.250:11435/health | jq .
   ```

---

## 2. Local Domain Names (`tiiny-bridge.local` / `tiiny-bridge.lan`)

You can access the bridge by domain name instead of raw IP using any of three methods:
1. **mDNS (`tiiny-bridge.local`):** The OpenWrt ImageBuilder script ([build-openwrt-wr1043nd-v1.sh](build-openwrt-wr1043nd-v1.sh)) includes `umdns` and sets the system hostname to `tiiny-bridge`, so `tiiny-bridge.local` resolves automatically over LAN even in offline PC-to-Router mode.
2. **Main Router DNS / `/etc/hosts` (`tiiny-bridge.lan`):** Map `192.168.1.250` on your main router's `dnsmasq` or run `scripts/setup-direct-lan-pc.sh --apply-hosts`.
3. **Tailscale MagicDNS:** Use `http://tiiny-router:11435/v1` remotely.

---

## 3. `Host:`-Based Protocol Dispatch

`tiiny-bridge` ([domains.go](domains.go)) inspects the first DNS label of the incoming `Host:` header (in addition to path prefixes like `/anthropic/*` and `/ollama/*`):

| Local Domain (`Host:`) | Routed Target on Tiiny | Example Base URL |
|---|---|---|
| `openai.tiiny.local` | OpenAI (`/v1/*` + `/v1/responses` adapter) | `http://openai.tiiny.local:11435/v1` |
| `anthropic.tiiny.local` | Anthropic (`/v1/messages`) | `http://anthropic.tiiny.local:11435` |
| `ollama.tiiny.local` | Ollama (`/api/chat`) | `http://ollama.tiiny.local:11435` |
| `auth.tiiny.local` | Auth control plane (`auth.api.tiiny.local`) | `http://auth.tiiny.local:11435` |
| `wifi.tiiny.local` | Wi-Fi control plane (`wifi.api.tiiny`) | `http://wifi.tiiny.local:11435` |
| `vault.tiiny.local` / `kb.tiiny.local` | Vault & Profile (`kb.tiiny.local`) | `http://vault.tiiny.local:11435` |
| `connector.tiiny.local` | Connectors (`connector.api.tiiny`) | `http://connector.tiiny.local:11435` |

