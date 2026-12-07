#!/usr/bin/env bash
# Restore TP-Link TL-WR1043ND v1 to factory defaults, stock OpenWrt 22.03.5, or TP-Link stock firmware.
# Safe by default: prints commands without making changes unless --yes is passed.
set -euo pipefail

ROUTER_IP="192.168.1.250"
ROUTER_USER="root"
MODE=""
IMAGE_PATH=""
CONFIRM=0

OPENWRT_URL="https://downloads.openwrt.org/releases/22.03.5/targets/ath79/generic/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin"
OPENWRT_FILE="openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin"
OPENWRT_SHA256="1dda6d6093732aa0d13368a3b57fbd7b764cf8d4c036c33831f76e877e77a80b"
MAX_TPLINK_BYTES=8126464 # 0x7C0000

usage() {
  cat <<'EOF'
Usage: router-restore.sh --mode <factory-reset|stock-openwrt|tplink-stock> [options]
  --router <ip>     Router SSH IP (default: 192.168.1.250)
  --user <user>     Router SSH user (default: root)
  --mode <mode>     factory-reset | stock-openwrt | tplink-stock
  --image <file>    Path to official TP-Link WR1043ND v1 firmware .bin (required for tplink-stock)
  --yes             Execute changes (without --yes, runs in dry-run mode)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --router) ROUTER_IP="$2"; shift 2 ;;
    --user) ROUTER_USER="$2"; shift 2 ;;
    --mode) MODE="$2"; shift 2 ;;
    --image) IMAGE_PATH="$2"; shift 2 ;;
    --yes) CONFIRM=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ -z "${MODE}" ]]; then
  echo "Error: --mode is required." >&2
  usage
  exit 1
fi

SSH_TARGET="${ROUTER_USER}@${ROUTER_IP}"

case "${MODE}" in
  factory-reset)
    echo "NOTE: firstboot wipes the writable overlay (tiiny-bridge config/binaries)."
    echo "      If flashed with a stripped ImageBuilder image, this resets to that stripped image's defaults."
    if [[ "${CONFIRM}" == "0" ]]; then
      echo "[dry-run] ssh ${SSH_TARGET} \"firstboot -y && reboot\""
      exit 0
    fi
    ssh "${SSH_TARGET}" "firstboot -y && reboot"
    ;;

  stock-openwrt)
    if [[ "${CONFIRM}" == "0" ]]; then
      echo "[dry-run] curl -fSL -o \"/tmp/${OPENWRT_FILE}\" \"${OPENWRT_URL}\""
      echo "[dry-run] echo \"${OPENWRT_SHA256}  /tmp/${OPENWRT_FILE}\" | sha256sum -c -"
      echo "[dry-run] scp \"/tmp/${OPENWRT_FILE}\" \"${SSH_TARGET}:/tmp/${OPENWRT_FILE}\""
      echo "[dry-run] ssh ${SSH_TARGET} \"sysupgrade -n /tmp/${OPENWRT_FILE}\""
      exit 0
    fi
    curl -fSL -o "/tmp/${OPENWRT_FILE}" "${OPENWRT_URL}"
    echo "${OPENWRT_SHA256}  /tmp/${OPENWRT_FILE}" | sha256sum -c -
    scp "/tmp/${OPENWRT_FILE}" "${SSH_TARGET}:/tmp/${OPENWRT_FILE}"
    ssh "${SSH_TARGET}" "sysupgrade -n /tmp/${OPENWRT_FILE}"
    ;;

  tplink-stock)
    if [[ -z "${IMAGE_PATH}" || ! -f "${IMAGE_PATH}" ]]; then
      echo "Error: --image <file> is required and must exist for --mode tplink-stock." >&2
      exit 1
    fi
    cat <<'WARN'
===========================================================================
WARNING: Flashing TP-Link stock firmware is the riskiest restore path!
- Verify the router label explicitly says: TL-WR1043ND Ver: 1.x
- Verify the firmware file is strictly for TL-WR1043ND v1 (NOT v2/v3).
- NEVER disconnect power while mtd is writing to flash.
===========================================================================
WARN
    ORIG_SIZE="$(wc -c < "${IMAGE_PATH}" | tr -d ' ')"
    BASENAME_LC="$(basename "${IMAGE_PATH}" | tr '[:upper:]' '[:lower:]')"
    NEED_STRIP=0
    if [[ "${BASENAME_LC}" == *boot* ]] || (( ORIG_SIZE > MAX_TPLINK_BYTES )); then
      NEED_STRIP=1
    fi

    STRIPPED_FILE="/tmp/tplink-stripped.bin"
    if [[ "${NEED_STRIP}" == "1" ]]; then
      OUT_BYTES=$((ORIG_SIZE - 131584))
      echo "Bootloader image detected (${BASENAME_LC}, ${ORIG_SIZE} bytes)."
      echo "Stripping first 0x20200 (131584) bytes -> expected output size: ${OUT_BYTES} bytes."
      if (( OUT_BYTES <= 0 )); then
        echo "Error: image too small after stripping 0x20200 bytes (${OUT_BYTES} bytes)." >&2
        exit 1
      fi
      if (( OUT_BYTES > MAX_TPLINK_BYTES )); then
        echo "Error: stripped image (${OUT_BYTES} bytes) exceeds max ${MAX_TPLINK_BYTES} bytes (0x7C0000)." >&2
        exit 1
      fi
      if [[ "${CONFIRM}" == "0" ]]; then
        echo "[dry-run] dd if=\"${IMAGE_PATH}\" of=\"${STRIPPED_FILE}\" bs=512 skip=257"
      else
        dd if="${IMAGE_PATH}" of="${STRIPPED_FILE}" bs=512 skip=257
      fi
    else
      OUT_BYTES="${ORIG_SIZE}"
      echo "No bootloader strip needed (${ORIG_SIZE} bytes <= ${MAX_TPLINK_BYTES} bytes)."
      if (( OUT_BYTES > MAX_TPLINK_BYTES )); then
        echo "Error: image (${OUT_BYTES} bytes) exceeds max ${MAX_TPLINK_BYTES} bytes (0x7C0000)." >&2
        exit 1
      fi
      if [[ "${CONFIRM}" == "0" ]]; then
        echo "[dry-run] cp \"${IMAGE_PATH}\" \"${STRIPPED_FILE}\""
      else
        cp "${IMAGE_PATH}" "${STRIPPED_FILE}"
      fi
    fi

    if [[ "${CONFIRM}" == "0" ]]; then
      echo "[dry-run] scp \"${STRIPPED_FILE}\" \"${SSH_TARGET}:/tmp/tplink-stripped.bin\""
      echo "[dry-run] ssh ${SSH_TARGET} \"mtd -r write /tmp/tplink-stripped.bin firmware\""
      exit 0
    fi
    scp "${STRIPPED_FILE}" "${SSH_TARGET}:/tmp/tplink-stripped.bin"
    ssh "${SSH_TARGET}" "mtd -r write /tmp/tplink-stripped.bin firmware"
    ;;

  *)
    echo "Error: invalid --mode '${MODE}'." >&2
    usage
    exit 1
    ;;
esac

