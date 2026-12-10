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
upx -q --best --lzma tiiny-bridge-mips
```
Measured on 2026-12-10 with Go 1.22 (`GOARCH=mips GOMIPS=softfloat`, `-ldflags="-s -w"`) and UPX 5.2.0: the stripped binary is `9,568,439` bytes (`9.13 MiB`) and packs to **`2,183,660` bytes (`2.08 MiB`, `22.82%`)**. The size grows with the code; measure your own build with `ls -l`.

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
opkg install kmod-usb-net-rndis kmod-usb-net-cdc-ether kmod-usb-net-cdc-ncm ca-bundle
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

## 4. Deployment Options on 8 MB Flash / 32 MB RAM (24.9 MB Usable)

> **Verified Hardware Findings:**
> - **UPX in `/tmp` OOMs on stock OpenWrt:** On stock OpenWrt `22.03.5` (`~8 MB` free RAM with `uhttpd`/`dnsmasq`/`firewall4` running), running `tiiny-bridge-linux-mips-upx` from `/tmp` triggers an OOM reboot because UPX unpacks the whole binary (about 9 MB for the build measured in section 1) into RAM. Use **Option A** (SquashFS XZ ImageBuilder, `USE_UPX=0`).
> - **Tiiny AC Power Loss:** Verified on hardware that Tiiny does **not** auto-boot after power is cut and restored (use a mini UPS or physical button pusher).

- **Option A (Recommended — Stripped SquashFS ImageBuilder):**
  Run [build-openwrt-wr1043nd-v1.sh](build-openwrt-wr1043nd-v1.sh) on an `x86_64` Linux host to strip `ppp`/`dnsmasq`/`odhcpd`/`firewall4` from SquashFS and embed `tiiny-bridge` directly (SquashFS XZ compresses the binary and Linux demand-pages it, so the whole binary is never unpacked into RAM as it is with UPX):
  ```sh
  cd go-bridge
  ./build-openwrt-wr1043nd-v1.sh
  ```
- **Option B (`tiiny-bridge-linux-mips-upx` from GitHub Releases):**
  Download the UPX-packed binary from GitHub Releases (`v0.2.0+`; about 2.1 MiB when built from the current code) for a stripped overlay or USB flash drive:
  ```sh
  scp tiiny-bridge-linux-mips-upx root@192.168.1.250:/usr/bin/tiiny-bridge
  scp go-bridge/tiiny-bridge.openwrt root@192.168.1.250:/etc/init.d/tiiny-bridge
  ssh root@192.168.1.250 "chmod +x /usr/bin/tiiny-bridge /etc/init.d/tiiny-bridge && /etc/init.d/tiiny-bridge enable && /etc/init.d/tiiny-bridge start"
  ```
- **Not supported: a binary fetched into `/tmp` at boot.** The init script starts `/usr/bin/tiiny-bridge` (or the path in `TIINY_BRIDGE_BIN`); it no longer looks for `/tmp/tiiny-bridge`. A binary in `/tmp` also occupies RAM, which this router does not have to spare (see the finding above).

Note: Tiiny's default USB gadget IP is `172.29.41.121` (the default of `TIINY_DEVICE_IP` in the init script).
