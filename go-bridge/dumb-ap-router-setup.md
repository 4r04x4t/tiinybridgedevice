# Másodlagos router (DHCP nélkül, fő routerre dugva) + Telegram Bot

Ez a felállás a másodlagos OpenWrt routert egy tiszta **USB-to-LAN + Telegram gateway** eszközként használja a fő routered alhálózatán, DHCP-ütközés nélkül.

## 1. Hálózati bekötés és fix LAN IP (OpenWrt)

1. Dugd a másodlagos router **LAN** portját (vagy ha a WAN port át van téve LAN bridge-be, azt) a **fő routered LAN portjába**.
2. Állíts be a másodlagos routeren egy **fix IP-t** a fő router tartományában (a fő router DHCP-poolján kívül, pl. ha a fő router `192.168.1.1`, akkor legyen `192.168.1.250`).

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

*(A `gateway` és `dns` kötelező, hogy a routeren futó Telegram bot elérje kifelé az `api.telegram.org`-ot!)*

## 2. DHCP szerver kikapcsolása a másodlagos routeren

`/etc/config/dhcp`:
```text
config dhcp 'lan'
    option interface 'lan'
    option ignore '1'
```
Vagy teljesen állítsd le, ha nincs rá szükség:
```sh
/etc/init.d/dnsmasq disable
/etc/init.d/dnsmasq stop
/etc/init.d/odhcpd disable
/etc/init.d/odhcpd stop
```

## 3. Tiiny USB interfész beállítása

Telepítsd a routerre az USB hálózati drivert (`kmod-usb-net-rndis` / `kmod-usb-net-cdc-ether`), majd vedd fel az `usb0` interfészt (általában `dhcp` kliensként kap IP-t a Tiiny-től, vagy fix USB IP):

`/etc/config/network`:
```text
config interface 'tiinyusb'
    option device 'usb0'
    option proto 'dhcp'
    option defaultroute '0'
```
*(Fontos az `option defaultroute '0'`, hogy a router internetforgalma ne az USB kábel felé akarjon menni, hanem maradjon a fő router `192.168.1.1` felé!)*

## 4. `tiiny-bridge` + Telegram Bot bekapcsolása

A [tiiny-bridge.openwrt](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tiiny-bridge.openwrt) fájlban:
- `LISTEN_ADDR="192.168.1.250:11435"` (vagy `"0.0.0.0:11435"`)
- `TIINY_DEVICE_IP="<a Tiiny USB IP-je>"`
- `TELEGRAM_BOT_TOKEN="<BotFather token>"`
- `TELEGRAM_ALLOWED_USERS="<a saját numerikus Telegram user ID-d>"` (kötelező a biztonság miatt — enélkül a bot mindenkit blokkol!)

### Miért jó ebben a felállásban a beépített Telegram Bot?
- **Nem kell port-forward a fő routeren**: a bot kifelé pollingol (`https://api.telegram.org`), így dupla NAT mögül is azonnal működik.
- **Parancsok Telegramon:**
  - `/status` — Tiiny USB elérhetőség és NPU állapot
  - `/models` — elérhető modellek listázása
  - `/load <model_id>` / `/unload <model_id>` — modell betöltése/leállítása
  - `/ask <kérdés>` (vagy sima szöveges üzenet) — közvetlen chat a Tiiny-n futó modellel

## 5. Kliensek csatlakozása a fő hálózatról (és távolról)
- **Otthoni LAN-ról:** `http://192.168.1.250:11435/v1` (Codex, DeepSeek harness, curl, stb.)
- **Távolról:** ha a **fő routereden** van WireGuard/VPN, ugyanúgy eléred a `192.168.1.250:11435`-öt (ha a fő routeren nincs WireGuard, akkor csak port-forwardold az UDP `51820`-at a `192.168.1.250`-re, és a másodlagos routeren futtatott WireGuard is működik!).

