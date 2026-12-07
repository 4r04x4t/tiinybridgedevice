# Opcionális WireGuard beállítás OpenWrt routerre (Split-Tunnel)

Ez a leírás egy külön WireGuard alhálózatot (`10.66.66.0/24`) hoz létre a routeren úgy, hogy a távoli eszközökről **csak** a Tiiny bridge forgalma menjen át a routeren (az internetes forgalmad helyben marad).

## 1. OpenWrt csomagok telepítése a routeren

```sh
opkg update
opkg install wireguard-tools kmod-wireguard luci-proto-wireguard
```

## 2. Kulcspárok generálása (router + távoli kliens)

```sh
# Routeren:
wg genkey | tee /etc/wireguard/router.key | wg pubkey > /etc/wireguard/router.pub
chmod 600 /etc/wireguard/router.key

# Kliens (laptop/telefon) kulcsa:
wg genkey | tee client.key | wg pubkey > client.pub
```

## 3. OpenWrt WireGuard interfész (`/etc/config/network`)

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

## 4. Tűzfal szabály (`/etc/config/firewall`)

Engedélyezd a WireGuard UDP portot WAN-ról, és tedd a `wg0` interfészt a `lan` zónába (vagy hozz létre külön zónát, ami csak a `11435`-ös portot éri el):

```text
config rule
    option name 'Allow-WireGuard'
    option src 'wan'
    option dest_port '51820'
    option proto 'udp'
    option target 'ACCEPT'
```

Add hozzá a `lan` zónához a `list network 'wg0'` sort, majd indítsd újra a hálózatot és tűzfalat:

```sh
/etc/init.d/network restart
/etc/init.d/firewall restart
```

## 5. Bridge kötése opcionálisan csak WireGuardra

A [tiiny-bridge.openwrt](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tiiny-bridge.openwrt) fájlban állítsd be:

```sh
LISTEN_ADDR="10.66.66.1:11435"
```

*(Ha `0.0.0.0:11435`-ön hagyod, LAN-ról és WireGuardról is elérhető.)*

## 6. Távoli kliens WireGuard konfiguráció (`tiiny-remote.conf`)

```ini
[Interface]
PrivateKey = <CLIENT_PRIVATE_KEY>
Address = 10.66.66.2/32

[Peer]
PublicKey = <ROUTER_PUBLIC_KEY>
Endpoint = <ROUTER_PUBLIC_IP_VAGY_DDNS>:51820
AllowedIPs = 10.66.66.0/24
PersistentKeepalive = 25
```

## 7. Ellenőrzés távolról

```bash
# Kapcsolat tesztje:
curl http://10.66.66.1:11435/health

# Codex ~/.codex/config.toml:
# base_url = "http://10.66.66.1:11435/v1"
```

