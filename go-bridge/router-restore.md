# Router Restore Guide (Factory Reset, Stock OpenWrt 22.03.5, and TP-Link Stock Firmware)

This guide covers all restore and rollback paths for **TP-Link TL-WR1043ND v1** (`ath79/generic`), using [router-restore.sh](../scripts/router-restore.sh) or manual commands.

---

## 1. WAN-Only Wiring Note
If you plug the router **only via its blue WAN port**, management access (`ssh`) may be blocked because OpenWrt's default firewall drops incoming traffic on the `wan` zone.
- **Before restoring**, plug your PC into one of the router's **LAN** ports (or ensure L2 `br-lan` passthrough from [lan-passthrough.md](lan-passthrough.md) is active).

---

## 2. Factory Reset Options (Wipe `tiiny-bridge` & Config)
> **Note:** A factory reset wipes the writable overlay (`/etc/init.d/tiiny-bridge`, `/usr/bin/tiiny-bridge` if placed in overlay, and all custom network settings) and returns to the defaults of whichever image is currently flashed. If you flashed a stripped ImageBuilder image, a factory reset returns to that stripped image—use Section 3 to return to full stock OpenWrt.

- **Via script / SSH:**
  ```sh
  ./scripts/router-restore.sh --router 192.168.1.250 --mode factory-reset --yes
  # Or manually over SSH:
  ssh root@192.168.1.250 "firstboot -y && reboot"
  ```
- **Hardware reset button:** Power on the router, wait until boot completes, then hold the **Reset** button for ~10 seconds until the LEDs flash and the router reboots.
- **OpenWrt Failsafe mode (if locked out of LAN IP):**
  1. Power on the router and press the **Reset / QSS** button repeatedly when the **SYS** LED starts blinking rapidly.
  2. Connect your PC to a LAN port with static IP `192.168.1.2/24`, connect to `192.168.1.1` via `ssh` or `telnet` (no password required), and run:
     ```sh
     firstboot -y && reboot
     ```

---

## 3. Return to Stock OpenWrt 22.03.5 (With LuCI & DHCP at `192.168.1.1`)
Use `sysupgrade -n` (`-n` discards all previous configuration) with the official OpenWrt `22.03.5` sysupgrade image:

- **Via script (dry-run first, then `--yes`):**
  ```sh
  ./scripts/router-restore.sh --router 192.168.1.250 --mode stock-openwrt
  ./scripts/router-restore.sh --router 192.168.1.250 --mode stock-openwrt --yes
  ```
- **Manual commands:**
  ```sh
  curl -fSL -o /tmp/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin \
    "https://downloads.openwrt.org/releases/22.03.5/targets/ath79/generic/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin"
  echo "1dda6d6093732aa0d13368a3b57fbd7b764cf8d4c036c33831f76e877e77a80b  /tmp/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin" | sha256sum -c -
  scp /tmp/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin root@192.168.1.250:/tmp/
  ssh root@192.168.1.250 "sysupgrade -n /tmp/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin"
  ```

---

## 4. Return to Official TP-Link Stock Firmware

> **WARNING:** Flashing TP-Link stock firmware from OpenWrt is the highest-risk operation.
> - Confirm the bottom label explicitly says **`TL-WR1043ND Ver: 1.x`** (never use v2/v3 images).
> - Official TP-Link images containing `"boot"` in the filename include a bootloader and **MUST** have the first `0x20200` (`131,584`) bytes stripped before writing to `firmware`, and the resulting file must not exceed `8,126,464` bytes (`0x7C0000`).
> - Verify details against the OpenWrt device wiki: <https://openwrt.org/toh/tp-link/tl-wr1043nd>
> - **Never** power off the router while `mtd` is writing.

- **Via script (checks size/bootloader header and strips `0x20200` bytes automatically):**
  ```sh
  ./scripts/router-restore.sh --router 192.168.1.250 --mode tplink-stock --image /path/to/wr1043nv1_en_boot.bin
  ./scripts/router-restore.sh --router 192.168.1.250 --mode tplink-stock --image /path/to/wr1043nv1_en_boot.bin --yes
  ```
- **Manual commands (for a bootloader-containing `.bin`):**
  ```sh
  dd if=/path/to/wr1043nv1_en_boot.bin of=/tmp/tplink-stripped.bin bs=512 skip=257
  scp /tmp/tplink-stripped.bin root@192.168.1.250:/tmp/tplink-stripped.bin
  ssh root@192.168.1.250 "mtd -r write /tmp/tplink-stripped.bin firmware"
  ```

---

## 5. Recovery if Bricked
1. **Try OpenWrt Failsafe first** (Section 2 above).
2. **Last resort — Serial console (UART):** Connect a **3.3V** USB-to-TTL serial adapter (`115200 8N1`) to the internal J1 UART header to access the U-Boot prompt and recover over TFTP.

