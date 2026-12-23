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
CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o tiiny-bridge-mips .
```
Measured on 2026-12-10 with Go 1.22 (`GOARCH=mips GOMIPS=softfloat`, `-ldflags="-s -w"`): the stripped binary is `9,633,975` bytes (`9.19 MiB`), and in the XZ SquashFS of an Option A image (section 4) it takes `2,398,646` bytes (`2.29 MiB`). The size grows with the code; measure your own build with `ls -l`.

- **Do not pack it with UPX:** a UPX-packed binary unpacks itself into anonymous RAM at every start, wherever it is stored: about 9.8 MB for this build (its writable segment has a `MemSiz` of `9,824,012` bytes), more than the about 7.9 MB the router has free.
- **Never build 32-bit targets with `-gcflags=all=-l`:** turning off inlining in every package gave binaries that panicked with nil-pointer dereferences inside `net/http` on `GOARCH=386`; `-gcflags=-l` (the main package only) is safe and saves about 87 KB of SquashFS.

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
> - **A UPX binary OOMs on stock OpenWrt:** On stock OpenWrt `22.03.5` (`~8 MB` free RAM with `uhttpd`/`dnsmasq`/`firewall4` running), running `tiiny-bridge-linux-mips-upx` from `/tmp` triggered an OOM reboot because UPX unpacks the whole binary (about 9.8 MB for the build measured in section 1) into RAM. The unpacking is the same wherever the file is stored. Use **Option A** (SquashFS XZ ImageBuilder, `USE_UPX=0`).
> - **Tiiny AC Power Loss:** Verified on hardware that Tiiny does **not** auto-boot after power is cut and restored (use a mini UPS or physical button pusher).

- **Option A (Recommended — Stripped SquashFS ImageBuilder):**
  Run [build-openwrt-wr1043nd-v1.sh](build-openwrt-wr1043nd-v1.sh) on an `x86_64` Linux host to strip `ppp`/`dnsmasq`/`odhcpd`/`firewall4` from SquashFS and embed `tiiny-bridge` directly (SquashFS XZ compresses the binary and Linux demand-pages it, so the whole binary is never unpacked into RAM as it is with UPX):
  ```sh
  cd go-bridge
  ./build-openwrt-wr1043nd-v1.sh --dry-run   # settings, package list and first-boot script; builds nothing
  ./build-openwrt-wr1043nd-v1.sh             # the build
  ./build-openwrt-wr1043nd-v1.sh --help      # every setting (environment variables)
  ```
  - **Work directory:** the ImageBuilder (about 150 MB), the image files and the image go to `WORK_DIR`, by default `go-bridge/openwrt-build` inside the repository (git-ignored). The build prints it; set `WORK_DIR=/some/other/dir` to keep them elsewhere.
  - **Go toolchain:** the binary is built in the pinned `docker.io/library/golang:1.22-alpine` container (`GO_IMAGE`) through `podman` or `docker`, the toolchain the gate and CI test with. `GO_BUILD=host` uses the `go` on `PATH` instead. The build prints the Go version it used.
  - **Size check:** the firmware partition of the TL-WR1043ND v1 is `8,192,000` bytes (`0x7d0000`; override with `FIRMWARE_PARTITION_SIZE`). It holds the sysupgrade image and, after it, the writable overlay that keeps your settings. The build fails when the image is larger than the partition, and prints the space left for the overlay, rounded down to whole 64 KiB erase blocks; below 512 KiB it warns. A trial build on 2026-12-10 gave a `7,340,861`-byte image, which leaves 768 KiB. `./build-openwrt-wr1043nd-v1.sh --check-image <file>` runs the same check on an image built earlier.
  - **First boot:** on a first install the image sets the hostname (`UCI_HOSTNAME`, default `tiiny-bridge`), turns off LAN DHCP, disables `radio0` and `wpad`, and adds `/etc/init.d/tiiny-bridge`, `/etc/wireguard` and `/etc/tiiny-bridge` to `/etc/sysupgrade.conf`. It then writes `/etc/tiiny-bridge/first-install-done`. An upgrade that keeps the settings (section 5) leaves the hostname, LAN DHCP and Wi-Fi as they were.
- **Not supported: Option B, the UPX-packed `tiiny-bridge-linux-mips-upx` from GitHub Releases.** A UPX binary unpacks itself into about 9.8 MB of RAM at every start, on the overlay or a USB drive as much as in `/tmp`, and this router has about 7.9 MB free (see the finding above). Use Option A.
- **Not supported: a binary fetched into `/tmp` at boot.** The init script starts `/usr/bin/tiiny-bridge` (or the path in `TIINY_BRIDGE_BIN`); it no longer looks for `/tmp/tiiny-bridge`. A binary in `/tmp` also occupies RAM, which this router does not have to spare (see the finding above).

Note: Tiiny's default USB gadget IP is `172.29.41.121` (the default of `TIINY_DEVICE_IP` in the init script).

---

## 5. Upgrading a Router Built with Option A

Read [docs/UPGRADING.md](../docs/UPGRADING.md) first: it lists bridge behaviour that changed on purpose and what you may have to do.

1. Build the new image; the build checks that it fits (for an image built elsewhere run `./build-openwrt-wr1043nd-v1.sh --check-image <file>`).
2. Copy it to the router and flash it **with** the configuration kept (plain `sysupgrade`, without `-n`):
   ```sh
   IMG=openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin
   scp "$IMG" root@192.168.1.250:/tmp/
   ssh root@192.168.1.250 'sysupgrade -l'              # lists the files that will be kept
   ssh root@192.168.1.250 "sysupgrade -v /tmp/$IMG"
   ```
3. What is kept: the OpenWrt configuration (`/etc/config/*`, including Wi-Fi, network and the hostname) and the paths in `/etc/sysupgrade.conf`, which the image adds on its first boot:
   - `/etc/tiiny-bridge` (`secrets.env`, the bridge state, the TLS certificate and the first-install marker),
   - `/etc/init.d/tiiny-bridge` (the init script with your settings),
   - `/etc/wireguard`.

   Because `/etc/tiiny-bridge/first-install-done` is kept, the first-boot script does not switch off the Wi-Fi or LAN DHCP and does not reset the hostname again; `wpad` is disabled only if `radio0` is. A router flashed earlier with a build that wrote no marker is recognised by its `/etc/tiiny-bridge` directory.

**Not kept:** `sysupgrade -n` and the WebUI firmware upload (`POST /router/upload-sysupgrade`, which runs `sysupgrade -n`) discard all settings. The router then boots like a first install: Wi-Fi off, LAN DHCP off, and `/etc/tiiny-bridge` (with `secrets.env`) is gone.

**Compare the init script after an upgrade.** `/etc/init.d/tiiny-bridge` is kept as it was, so after an upgrade the router runs the init script of the **older** build, not the one shipped in the new image. Settings added to the init script since then (for example `TIINY_MCP_ROOT`, `TELEGRAM_ADMIN_USERS` or `TIINY_INSECURE_NO_AUTH`) are missing from it and the bridge uses their built-in defaults. The shipped script is still on the read-only root, so compare the two:
```sh
diff -u /etc/init.d/tiiny-bridge /rom/etc/init.d/tiiny-bridge
```
To take the new script, copy `/rom/etc/init.d/tiiny-bridge` over `/etc/init.d/tiiny-bridge`, enter your values again (secrets belong in `/etc/tiiny-bridge/secrets.env`, not in the script), and run `/etc/init.d/tiiny-bridge restart`.
