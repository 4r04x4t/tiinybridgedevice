# TP-Link TL-WR1043ND v1 — Stripped OpenWrt 22.03.5 (`ath79/generic`) Guide

Target hardware:
- **SoC / Arch:** Atheros AR9132 (**MIPS 24Kc big-endian**, no FPU → `GOARCH=mips GOMIPS=softfloat`)
- **Flash / RAM:** **8 MB Flash / 32 MB RAM**
- **OpenWrt Release:** `22.03.5` (`https://downloads.openwrt.org/releases/22.03.5/targets/ath79/generic/`)

> **Critical:** TL-WR1043ND v1 is **big-endian `mips`**, NOT `mipsle`. Always build with `GOOS=linux GOARCH=mips GOMIPS=softfloat`.

---

## 1. Cross-Compile for TL-WR1043ND v1

```sh
cd go-bridge
CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o tiiny-bridge-mips .
```
*(Optional: compress with `upx --best --lzma tiiny-bridge-mips` to shrink the `~6.6 MB` binary down to `~2.0 MB` for 8 MB flash.)*

---

## 2. Strip Unnecessary Services & Packages on OpenWrt 22.03.5

Because the router has **32 MB RAM** and **8 MB Flash** and acts purely as a no-DHCP USB-to-LAN bridge behind your main router, disable and remove unused services:

```sh
# 1. Disable DHCP, DNS, IPv6 DHCP, and LuCI web UI to save RAM
/etc/init.d/dnsmasq disable && /etc/init.d/dnsmasq stop
/etc/init.d/odhcpd disable && /etc/init.d/odhcpd stop
/etc/init.d/uhttpd disable && /etc/init.d/uhttpd stop

# 2. Optional: remove PPPoE / LuCI / IPv6 packages if you need more flash space
opkg remove ppp ppp-mod-pppoe odhcp6c luci luci-ssl uhttpd 2>/dev/null || true

# 3. Install only USB-net drivers + TLS CA bundle (for Telegram HTTPS)
opkg update
opkg install kmod-usb-net-rndis kmod-usb-net-cdc-ether ca-bundle
```

---

## 3. Configure Static LAN + Tiiny USB (`/etc/config/network`)

```text
config interface 'lan'
    option device 'br-lan'
    option proto 'static'
    option ipaddr '192.168.1.250'
    option netmask '255.255.255.0'
    option gateway '192.168.1.1'
    list dns '192.168.1.1'

config interface 'tiinyusb'
    option device 'usb0'
    option proto 'dhcp'
    option defaultroute '0'
```

Disable LAN DHCP in `/etc/config/dhcp`:
```text
config dhcp 'lan'
    option interface 'lan'
    option ignore '1'
```

Apply network changes:
```sh
/etc/init.d/network restart
```

---

## 4. Deploy `tiiny-bridge`

If your stripped overlay has enough space (e.g. with UPX or OpenWrt ImageBuilder), copy to `/usr/bin/tiiny-bridge`:
```sh
scp tiiny-bridge-mips root@192.168.1.250:/usr/bin/tiiny-bridge
scp go-bridge/tiiny-bridge.openwrt root@192.168.1.250:/etc/init.d/tiiny-bridge
ssh root@192.168.1.250 "chmod +x /usr/bin/tiiny-bridge /etc/init.d/tiiny-bridge && /etc/init.d/tiiny-bridge enable && /etc/init.d/tiiny-bridge start"
```

> **If 8 MB Flash is still too tight:** Place `tiiny-bridge-mips` on a small USB flash drive (via a passive/powered USB hub alongside Tiiny) or fetch it into `/tmp/tiiny-bridge` at boot (`32 MB` RAM). Keep `TIINY_MAX_CONTEXT_CHARS="32000"` and `TIINY_MAX_OUTPUT_TOKENS="2048"` to stay light on router memory.
