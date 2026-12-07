# LAN Passthrough Modes (L2 Switch, L3 USB Forwarding & L7 Bridge Passthrough)

`tiiny-bridge` and OpenWrt support three complementary LAN passthrough layers:

---

## 1. L2 Switch Passthrough (Bridge WAN Port into `br-lan`)
On a secondary no-DHCP router (such as TP-Link TL-WR1043ND v1), bridging the WAN port into `br-lan` turns all 5 Ethernet ports into a **wire-speed transparent switch**. You can plug your main router into the WAN port and your workstation into any LAN port without NAT or double-routing.

On OpenWrt 22.03.5 (`ath79/generic` DSA/swconfig):
```sh
# Remove separate wan interface and add its port (e.g. wan or eth0.2) to br-lan
uci delete network.wan
uci delete network.wan6 2>/dev/null || true
uci add_list network.@device[0].ports='wan'
uci commit network
/etc/init.d/network restart
```
*(Verify your WAN port name first with `ip link` — on some `ath79` boards it is `wan`, on older `swconfig` boards it is configured under `config switch_vlan`.)*

---

## 2. L3 USB Subnet Passthrough (`lan` → `tiinyusb` Forwarding)
To let LAN devices reach Tiiny's USB IP (`172.29.41.121`) directly (for example for `tiiny-remote` or `tiiny-control-panel`), enable forwarding + masquerade between the `lan` zone and `tiinyusb` (`usb0`) in `/etc/config/firewall`:

```text
config zone
    option name 'tiinyusb'
    list network 'tiinyusb'
    option input 'ACCEPT'
    option output 'ACCEPT'
    option forward 'REJECT'
    option masq '1'

config forwarding
    option src 'lan'
    option dest 'tiinyusb'
```
Apply with `/etc/init.d/firewall restart`.

---

## 3. L7 Bridge Transparent Passthrough (`--lan-passthrough`)
When `--lan-passthrough` (`BRIDGE_LAN_PASSTHROUGH="true"`) is enabled on `tiiny-bridge`:
- Requests on `:11435` skip JSON rewriting/normalization (`/v1/models`, `/v1/responses` translation, `--web-tools`, and `--max-context-chars`) and are relayed transparently via `httputil.ReverseProxy` (including SSE and WebSockets).
- `/health`, `/stats`, `--bridge-token`, and the `--pinned-model` Watchdog remain active.
- `/health` reports `"lan_passthrough": true`.

