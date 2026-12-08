# Observed Tiiny Hardware, USB, Network & API Interfaces

This document records the exact interfaces, USB descriptors, network topology, and endpoint schemas observed live from **Tiiny AI Pocket Lab** connected to **TP-Link TL-WR1043ND v1 (OpenWrt 22.03.5)**.

---

## 1. USB-C Hardware Descriptors (`0525:a4a1`)

When connected to the router's EHCI USB 2.0 host (`1b000100.usb`), Tiiny enumerates as a composite USB gadget:
- **Vendor / Product ID:** `idVendor=0525`, `idProduct=a4a1`
- **Manufacturer:** `Tiiny`
- **Device Class:** `bDeviceClass=ef` (`0xEF` Miscellaneous), `bConfigurationValue=1`, 3 interfaces:

| USB Interface | Class / SubClass / Protocol | Function | Modalias |
|---|---|---|---|
| `1-1:1.0` | `02` / `0d` / `00` | **CDC Network Control Model (NCM)** | `usb:v0525pA4A1d0200dcEFdsc02dp01ic02isc0Dip00in00` |
| `1-1:1.1` | `0a` / `00` / `01` | **CDC Network Data** | `usb:v0525pA4A1d0200dcEFdsc02dp01ic0Aisc00ip01in01` |
| `1-1:1.2` | `08` / `06` / `50` | **Mass Storage** | `usb:v0525pA4A1d0200dcEFdsc02dp01ic08isc06ip50in02` |

> **OpenWrt Driver Requirement:** Because Tiiny uses **CDC-NCM** (`02/0d`), `kmod-usb-net-cdc-ncm` is **required** to create the `usb0` network interface (`cdc_ether` and `rndis_host` alone will not bind `usb0`).

---

## 2. USB Network Interface (`usb0`) & `/30` DHCP Lease

- Tiiny runs a DHCP server on its USB gadget side (`usb0`, MTU `1500`, 12-hour lease `43200s`).
- Observed point-to-point `/30` subnet (`172.27.3.44/30`):
  - **Tiiny device IP (DHCP server):** `172.27.3.45`
  - **Router / Host IP (`usb0`):** `172.27.3.46/30` (broadcast `172.27.3.47`)
- Configure OpenWrt `network.tiinyusb` with `option proto 'dhcp'` and **`option defaultroute '0'`** so router internet traffic is never routed into USB.
- Because the `/30` subnet can differ from older `172.29.41.121` documentation, verify the assigned peer IP with `logread | grep udhcpc` or `ip addr show usb0` on the router.

---

## 3. Discovery & Metadata Endpoint (`UDP 39217` / `TCP 39218 /device.json`)

- **UDP Discovery:** Port `39217`, token `GADGET_DISCOVER_V1`, mDNS/DNS-SD service `_gadget._tcp`.
- **HTTP Metadata:** `GET http://<tiiny-ip>:39218/device.json` (also proxied by `tiiny-bridge` at `/device.json`).
- Observed `device.json` fields (`schema_version: "1"`):
  - Identity: `device_name`, `device_id`, `serial_number`, `hostname` (`tiinyhost`), `transport` (`["lan", "usb"]`)
  - `usb` object: `interface` (`"usb0"`), `active` (`1`), `network` (`"172.27.3.44/30"`), `device_ip` (`"172.27.3.45"`), `host_ip` (`"172.27.3.46"`), `sn_derived_link_local_ipv6`, `link_local_ipv6`, `device_mac`, `host_mac`, `storage_policy` (`"enabled"`)
  - `ipv4_addresses`: lists both `usb0` (`172.27.3.45`) and `wlan0` (Tiiny's Wi-Fi LAN IP)
  - `ipv6_addresses`: link-local `fe80::...` addresses on `usb0` and `wlan0`
  - `preferred_endpoints`: includes `wlan0` IPv6 link-local (`recommendation_reason: "vpn_bypass_same_link"`, `host_zone_id_required: true`), IPv4 `usb0`, and IPv4 `wlan0`

---

## 4. Virtual `Host:` Subsystems & Auth Behavior

All HTTP/WebSocket APIs on Tiiny share port `80` (plus `5555` for OS upgrades) and dispatch by the `Host:` header:

| Subsystem | `Host:` Header | Bridge Route (`:11435`) |
|---|---|---|
| OpenAI-compatible API | `openai.api.tiiny` | `/v1/*` (or `Host: openai.*`) |
| Anthropic-compatible API | `anthropic.api.tiiny` | `/anthropic/*` (or `Host: anthropic.*`) |
| Ollama-compatible API | `ollama.api.tiiny` | `/ollama/*` (or `Host: ollama.*`) |
| Auth & Device Activation | `auth.api.tiiny.local` | `/manage/auth/*` (or `Host: auth.*`) |
| Wi-Fi Management | `wifi.api.tiiny` | `/manage/wifi/*` (or `Host: wifi.*`) |
| Vault & Personalization | `kb.tiiny.local` | `/manage/vault/*` (or `Host: vault.*` / `kb.*`) |
| Connectors & Custom MCP | `connector.api.tiiny` | `/manage/connector/*` (or `Host: connector.*`) |
| Agent Store / Downloads | `agents.api.tiiny`, `p8800.api.tiiny` | `Host: agents.*`, `Host: p8800.*` |
| Models, NPU, System | `<tiiny-ip>` | `/api/v1/*` |
| Firmware Upgrades | `upgrade.api.tiiny:5555` | `--tiinyos-compat` (`:5555`) |

- **Observed unauthenticated `/v1/models` response:** Returns HTTP `401` with flat JSON (`{"error": "unauthorized", "reason": "missing_token", "message": "Missing token: send 'Authorization: Bearer <token>' or 'x-api-key: <token>' (HTTP) or 'Sec-WebSocket-Protocol: bearer, <token>' (WebSocket)."}`), which `tiiny-bridge` normalizes to standard OpenAI `{"error": {"message", "type": "authentication_error", "code": "missing_token"}}`.
- **Power-loss hardware note:** Tiiny does not auto-power-on after AC power loss; a physical button press (or UPS / smart button pusher) is required.
