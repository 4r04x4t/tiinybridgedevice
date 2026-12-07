# Optional WireGuard Setup on OpenWrt (Split-Tunnel)

This guide creates a dedicated WireGuard subnet (`10.66.66.0/24`) on your OpenWrt router so remote devices route **only** Tiiny bridge traffic through the router while keeping normal internet traffic local.

## 1. Install OpenWrt Packages

```sh
opkg update
opkg install wireguard-tools kmod-wireguard luci-proto-wireguard
```

## 2. Generate Key Pairs (Router + Remote Client)

```sh
# On the router:
wg genkey | tee /etc/wireguard/router.key | wg pubkey > /etc/wireguard/router.pub
chmod 600 /etc/wireguard/router.key

# On the remote client (laptop/phone):
wg genkey | tee client.key | wg pubkey > client.pub
```

## 3. OpenWrt WireGuard Interface (`/etc/config/network`)

```text
config interface 'wg0'
    option proto 'wireguard'
    option private_key '<ROUTER_PRIVATE_KEY>'
    option listen_port '51820'
    list addresses '10.66.66.1/24'

config wireguard_wg0
    option description 'laptop-remote'
    option public_key '<CLIENT_PUBLIC_KEY>'
    option route_allowed_ips '1'
    list allowed_ips '10.66.66.2/32'
```

## 4. Firewall Rule (`/etc/config/firewall`)

Allow WireGuard UDP port `51820` from WAN and add `wg0` to the `lan` zone (or create a restricted zone that only allows port `11435`):

```text
config rule
    option name 'Allow-WireGuard'
    option src 'wan'
    option dest_port '51820'
    option proto 'udp'
    option target 'ACCEPT'
```

Add `list network 'wg0'` to your `lan` zone, then restart network and firewall:

```sh
/etc/init.d/network restart
/etc/init.d/firewall restart
```

## 5. Optional: Bind Bridge Strictly to WireGuard

In [tiiny-bridge.openwrt](tiiny-bridge.openwrt):
```sh
LISTEN_ADDR="10.66.66.1:11435"
```
*(Leave as `0.0.0.0:11435` to allow both LAN and WireGuard clients.)*

## 6. Remote Client WireGuard Config (`tiiny-remote.conf`)

```ini
[Interface]
PrivateKey = <CLIENT_PRIVATE_KEY>
Address = 10.66.66.2/32

[Peer]
PublicKey = <ROUTER_PUBLIC_KEY>
Endpoint = <ROUTER_PUBLIC_IP_OR_DDNS>:51820
AllowedIPs = 10.66.66.0/24
PersistentKeepalive = 25
```

## 7. Remote Verification

```bash
curl http://10.66.66.1:11435/health
```
Codex `~/.codex/config.toml`:
```toml
base_url = "http://10.66.66.1:11435/v1"
```
