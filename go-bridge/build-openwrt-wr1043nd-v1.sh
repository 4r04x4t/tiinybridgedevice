#!/usr/bin/env bash
# Build a stripped OpenWrt 22.03.5 (ath79/generic) sysupgrade image for TP-Link TL-WR1043ND v1
# with tiiny-bridge pre-embedded in SquashFS.
#
# Usage:
#   ./build-openwrt-wr1043nd-v1.sh                     build the image
#   ./build-openwrt-wr1043nd-v1.sh --dry-run           print the settings and the first-boot script
#   ./build-openwrt-wr1043nd-v1.sh --check-image FILE  check that an image fits the firmware partition
#   ./build-openwrt-wr1043nd-v1.sh --help              print this text
#
# Environment [default]:
#   WORK_DIR        where the ImageBuilder (about 150 MB), the image files and the
#                   image are kept [go-bridge/openwrt-build, inside the repository,
#                   git-ignored]; the build prints it
#   GO_BUILD        "container": GO_IMAGE through podman or docker, the toolchain
#                   the gate and CI use; "host": the go on PATH [container]
#   GO_IMAGE        [docker.io/library/golang:1.22-alpine]
#   FIRMWARE_PARTITION_SIZE  firmware partition in bytes [8192000 = 0x7d0000]
#   OPENWRT_VER, IB_MIRROR, IB_SHA256  ImageBuilder release [22.03.5], mirror, checksum
#   KEEP_WIFI       0 leaves out the Wi-Fi driver and wpad [1]
#   WITH_MDNS, WITH_WIREGUARD  include umdns / WireGuard [1, 1]
#   USE_UPX         1 packs the binary with UPX [0]. Do not use it for this
#                   router: a packed binary unpacks itself into about 9.8 MB
#                   of RAM at every start, more than the about 7.9 MB the
#                   TL-WR1043ND v1 has free
#   UCI_HOSTNAME    hostname set on a first install [tiiny-bridge]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OPENWRT_VER="${OPENWRT_VER:-22.03.5}"
IB_MIRROR="${IB_MIRROR:-http://ftp.halifax.rwth-aachen.de/openwrt}"
IB_ARCHIVE="openwrt-imagebuilder-${OPENWRT_VER}-ath79-generic.Linux-x86_64.tar.xz"
IB_URL="${IB_MIRROR}/releases/${OPENWRT_VER}/targets/ath79/generic/${IB_ARCHIVE}"
IB_SHA256="${IB_SHA256:-2ee4f0c0cb547e01e0b53a8cc991ca7d3070cdc8efb1f77b346a1bc76c7387fb}"
WORK_DIR="${WORK_DIR:-${SCRIPT_DIR}/openwrt-build}"
USE_UPX="${USE_UPX:-0}"
KEEP_WIFI="${KEEP_WIFI:-1}"
WITH_MDNS="${WITH_MDNS:-1}"
WITH_WIREGUARD="${WITH_WIREGUARD:-1}"
UCI_HOSTNAME="${UCI_HOSTNAME:-tiiny-bridge}"
GO_BUILD="${GO_BUILD:-container}"
GO_IMAGE="${GO_IMAGE:-docker.io/library/golang:1.22-alpine}"
# Size of the firmware partition of tplink_tl-wr1043nd-v1 (0x7d0000); the
# sysupgrade image and the writable overlay share it.
FIRMWARE_PARTITION_SIZE="${FIRMWARE_PARTITION_SIZE:-8192000}"
MAX_BRIDGE_BYTES="${MAX_BRIDGE_BYTES:-10400000}"
ERASE_BLOCK_SIZE=65536 # flash erase block: the overlay uses whole blocks
MIN_OVERLAY_SIZE=524288 # below this the overlay is warned about

# The hostname is written into a shell script on the image, so only plain
# host name characters are accepted.
if [[ ! "${UCI_HOSTNAME}" =~ ^[A-Za-z0-9][A-Za-z0-9-]{0,62}$ ]]; then
  echo "Error: UCI_HOSTNAME must be letters, digits and hyphens (got '${UCI_HOSTNAME}')." >&2
  exit 1
fi
if [[ "${GO_BUILD}" != "container" && "${GO_BUILD}" != "host" ]]; then
  echo "Error: GO_BUILD must be 'container' or 'host' (got '${GO_BUILD}')." >&2
  exit 1
fi
if [[ ! "${FIRMWARE_PARTITION_SIZE}" =~ ^([1-9][0-9]*|0[xX][0-9a-fA-F]+)$ ]]; then
  echo "Error: FIRMWARE_PARTITION_SIZE must be a byte count (got '${FIRMWARE_PARTITION_SIZE}')." >&2
  exit 1
fi
FIRMWARE_PARTITION_SIZE=$((FIRMWARE_PARTITION_SIZE))

# usage prints the comment block at the top of this file.
usage() {
  awk 'NR > 1 && !/^#/ { exit } NR > 1 { sub(/^# ?/, ""); print }' "${BASH_SOURCE[0]}"
}

DRY_RUN=0
CHECK_IMAGE=""
case "${1:-}" in
  "") ;;
  -h|--help) usage; exit 0 ;;
  --dry-run) DRY_RUN=1 ;;
  --check-image)
    CHECK_IMAGE="${2:-}"
    if [[ ! -f "${CHECK_IMAGE}" ]]; then
      echo "Error: --check-image needs an image file." >&2
      exit 1
    fi
    ;;
  *)
    echo "Error: unknown argument '$1' (use --dry-run or --check-image FILE)." >&2
    exit 1
    ;;
esac

EXTRA_PKGS=""
if [[ "${KEEP_WIFI}" == "0" ]]; then
  EXTRA_PKGS="-wpad-basic-wolfssl -kmod-ath9k -hostapd-common"
fi
if [[ "${WITH_MDNS}" == "1" ]]; then
  EXTRA_PKGS="${EXTRA_PKGS} umdns"
fi
if [[ "${WITH_WIREGUARD}" == "1" ]]; then
  EXTRA_PKGS="${EXTRA_PKGS} kmod-wireguard wireguard-tools"
fi

PACKAGES="-ppp -ppp-mod-pppoe -dnsmasq -odhcpd-ipv6only -odhcp6c -nftables -firewall4 -kmod-nft-offload kmod-usb-net-rndis kmod-usb-net-cdc-ether kmod-usb-net-cdc-ncm ca-bundle ${EXTRA_PKGS}"
PACKAGES="$(echo "${PACKAGES}" | xargs)"

# GO_MIPS_BUILD is the build command inside the container; the host build
# below runs the same command. -gcflags=-l turns off inlining in the main
# package only (not all=-l): about 450 KB less code to page in from SquashFS
# on the router, see docs/tasks/BUDGET.md.
GO_MIPS_BUILD='CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w"'

# container_engine prints podman or docker, whichever is installed first.
container_engine() {
  local engine
  for engine in podman docker; do
    if command -v "${engine}" >/dev/null 2>&1; then
      echo "${engine}"
      return 0
    fi
  done
  echo "Error: neither podman nor docker found; install one or set GO_BUILD=host." >&2
  return 1
}

# build_bridge_binary builds the MIPS binary into the directory $1. By default
# it uses the pinned container image (GO_IMAGE), the toolchain the gate and CI
# test with; the host's go, whose version may differ, only with GO_BUILD=host.
build_bridge_binary() {
  local out_dir="$1" engine
  local -a opts
  if [[ "${GO_BUILD}" == "host" ]]; then
    command -v go >/dev/null 2>&1 || { echo "Error: GO_BUILD=host, but go is not on PATH." >&2; exit 1; }
    echo "==> Go toolchain (host): $(go version)"
    case "$(go version)" in
      *" go1.22."*|*" go1.22 "*) ;;
      *) echo "Error: GO_BUILD=host needs Go 1.22; a newer Go links a much larger binary (docs/tasks/BUDGET.md)." >&2; exit 1 ;;
    esac
    (cd "${SCRIPT_DIR}" && CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o "${out_dir}/tiiny-bridge" .)
    return
  fi
  engine="$(container_engine)" || exit 1
  echo "==> Go toolchain: ${GO_IMAGE} (${engine}):"
  opts=(--rm -v "${SCRIPT_DIR}:/src:Z" -v "${out_dir}:/out:Z" -w /src)
  if [[ "${engine}" == "podman" ]]; then opts+=(--no-hosts); fi
  "${engine}" run "${opts[@]}" "${GO_IMAGE}" sh -c "go version && ${GO_MIPS_BUILD} -o /out/tiiny-bridge ."
}

# check_binary_size fails when the stripped binary $1 is larger than
# MAX_BRIDGE_BYTES: its code pages must fit the page cache of the router.
check_binary_size() {
  local size
  size=$(($(wc -c < "$1")))
  if (( size > MAX_BRIDGE_BYTES )); then
    echo "Error: the bridge binary is ${size} bytes, over MAX_BRIDGE_BYTES (${MAX_BRIDGE_BYTES}). Wrong Go version or missing -gcflags=-l?" >&2
    return 1
  fi
  echo "==> Bridge binary: ${size} of at most ${MAX_BRIDGE_BYTES} bytes"
}

# check_image_size fails when the sysupgrade image $1 does not fit the
# firmware partition, and reports the space left for the writable overlay:
# the rest of the partition in whole erase blocks.
check_image_size() {
  local size free overlay
  size=$(($(wc -c < "$1")))
  if (( size > FIRMWARE_PARTITION_SIZE )); then
    echo "Error: the image is ${size} bytes, $((size - FIRMWARE_PARTITION_SIZE)) bytes larger than the firmware partition (${FIRMWARE_PARTITION_SIZE} bytes)." >&2
    return 1
  fi
  free=$((FIRMWARE_PARTITION_SIZE - size))
  overlay=$((free / ERASE_BLOCK_SIZE * ERASE_BLOCK_SIZE))
  echo "==> Image: ${size} of ${FIRMWARE_PARTITION_SIZE} bytes; space left for the overlay: ${overlay} bytes ($((overlay / 1024)) KiB)"
  if (( overlay < MIN_OVERLAY_SIZE )); then
    echo "Warning: less than $((MIN_OVERLAY_SIZE / 1024)) KiB left for the overlay; settings and state may not fit." >&2
  fi
}

FIRST_BOOT_SCRIPT="/etc/uci-defaults/99-tiiny-bridge-hostname"

# first_boot_script prints the uci-defaults script that OpenWrt runs on the
# first boot after a flash. OpenWrt runs it again after every sysupgrade,
# because the scripts are not marked done in the kept configuration, so the
# owner-visible settings (hostname, LAN DHCP, Wi-Fi) are applied only on a
# first install. A first install leaves a marker under /etc/tiiny-bridge,
# which sysupgrade keeps; an older build that wrote no marker is recognised
# by /etc/tiiny-bridge itself. The sysupgrade.conf lines are ensured on
# every boot.
first_boot_script() {
  printf '#!/bin/sh\n'
  printf "TIINY_HOSTNAME='%s'\n" "${UCI_HOSTNAME}"
  cat <<'EOF'
MARKER=/etc/tiiny-bridge/first-install-done
for keep in /etc/init.d/tiiny-bridge /etc/wireguard /etc/tiiny-bridge; do
  grep -qxF "$keep" /etc/sysupgrade.conf 2>/dev/null || echo "$keep" >> /etc/sysupgrade.conf
done
if [ -e "$MARKER" ] || [ -d /etc/tiiny-bridge ]; then
  # Upgrade with kept settings: wpad follows the radio state the owner kept.
  if [ "$(uci -q get wireless.radio0.disabled)" = 1 ] && [ -x /etc/init.d/wpad ]; then
    /etc/init.d/wpad disable
  fi
  exit 0
fi
uci set system.@system[0].hostname="$TIINY_HOSTNAME"
uci set dhcp.lan.ignore='1'
uci -q set wireless.radio0.disabled='1'
uci commit system
uci commit dhcp
uci -q commit wireless
[ -x /etc/init.d/wpad ] && /etc/init.d/wpad disable
mkdir -p /etc/tiiny-bridge && chmod 0700 /etc/tiiny-bridge
: > "$MARKER"
exit 0
EOF
}

if [[ -n "${CHECK_IMAGE}" ]]; then
  check_image_size "${CHECK_IMAGE}"
  exit 0
fi

if [[ "${DRY_RUN}" == "1" ]]; then
  echo "[dry-run] WORK_DIR=${WORK_DIR}"
  echo "[dry-run] OPENWRT_VER=${OPENWRT_VER}"
  echo "[dry-run] IB_URL=${IB_URL}"
  echo "[dry-run] USE_UPX=${USE_UPX}"
  echo "[dry-run] KEEP_WIFI=${KEEP_WIFI}"
  echo "[dry-run] WITH_MDNS=${WITH_MDNS}"
  echo "[dry-run] UCI_HOSTNAME=${UCI_HOSTNAME}"
  echo "[dry-run] GO_BUILD=${GO_BUILD}"
  echo "[dry-run] GO_IMAGE=${GO_IMAGE}"
  echo "[dry-run] FIRMWARE_PARTITION_SIZE=${FIRMWARE_PARTITION_SIZE}"
  echo "[dry-run] PACKAGES=${PACKAGES}"
  echo "[dry-run] first-boot script ${FIRST_BOOT_SCRIPT}:"
  first_boot_script | sed 's/^/[dry-run]   /'
  exit 0
fi

mkdir -p "${WORK_DIR}/files/usr/bin" "${WORK_DIR}/files/etc/init.d" "${WORK_DIR}/files/etc/uci-defaults"
echo "==> Work directory: ${WORK_DIR}"

echo "==> Building tiiny-bridge-mips (GOARCH=mips GOMIPS=softfloat)..."
build_bridge_binary "${WORK_DIR}/files/usr/bin"
check_binary_size "${WORK_DIR}/files/usr/bin/tiiny-bridge"

if [[ "${USE_UPX}" == "1" ]]; then
  if ! command -v upx >/dev/null 2>&1; then
    echo "Error: USE_UPX=1 requested, but upx is not installed." >&2
    exit 1
  fi
  echo "==> Packing binary with UPX (--best --lzma)..."
  upx -q --best --lzma "${WORK_DIR}/files/usr/bin/tiiny-bridge"
fi

chmod 0755 "${WORK_DIR}/files/usr/bin/tiiny-bridge"
cp "${SCRIPT_DIR}/tiiny-bridge.openwrt" "${WORK_DIR}/files/etc/init.d/tiiny-bridge"
chmod 0755 "${WORK_DIR}/files/etc/init.d/tiiny-bridge"
first_boot_script > "${WORK_DIR}/files${FIRST_BOOT_SCRIPT}"
chmod 0755 "${WORK_DIR}/files${FIRST_BOOT_SCRIPT}"

IB_DIR="${WORK_DIR}/openwrt-imagebuilder-${OPENWRT_VER}-ath79-generic.Linux-x86_64"
if [[ ! -d "${IB_DIR}" ]]; then
  if [[ ! -f "${WORK_DIR}/${IB_ARCHIVE}" ]]; then
    echo "==> Downloading OpenWrt ImageBuilder ${OPENWRT_VER}..."
    curl -fSL -o "${WORK_DIR}/${IB_ARCHIVE}" "${IB_URL}"
  fi
  echo "==> Verifying SHA256..."
  (cd "${WORK_DIR}" && echo "${IB_SHA256}  ${IB_ARCHIVE}" | sha256sum -c -)
  echo "==> Extracting ImageBuilder..."
  tar -xf "${WORK_DIR}/${IB_ARCHIVE}" -C "${WORK_DIR}"
fi

echo "==> Configuring ImageBuilder mirror (${IB_MIRROR})..."
sed -i "s|https://downloads.openwrt.org|${IB_MIRROR}|g" "${IB_DIR}/repositories.conf"

echo "==> Building sysupgrade image for tplink_tl-wr1043nd-v1..."
make -C "${IB_DIR}" image \
  PROFILE="tplink_tl-wr1043nd-v1" \
  PACKAGES="${PACKAGES}" \
  FILES="${WORK_DIR}/files"

BIN_PATH="$(find "${IB_DIR}/bin/targets/ath79/generic" -maxdepth 1 -name '*tl-wr1043nd-v1*sysupgrade.bin' | head -n 1)"
if [[ -z "${BIN_PATH}" ]]; then
  echo "Error: sysupgrade.bin not found after build." >&2
  exit 1
fi
echo "==> Built image: ${BIN_PATH}"
ls -lh "${BIN_PATH}"
check_image_size "${BIN_PATH}"

