#!/usr/bin/env bash
# Build a stripped OpenWrt 22.03.5 (ath79/generic) sysupgrade image for TP-Link TL-WR1043ND v1
# with tiiny-bridge pre-embedded in SquashFS.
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

# The hostname is written into a shell script on the image, so only plain
# host name characters are accepted.
if [[ ! "${UCI_HOSTNAME}" =~ ^[A-Za-z0-9][A-Za-z0-9-]{0,62}$ ]]; then
  echo "Error: UCI_HOSTNAME must be letters, digits and hyphens (got '${UCI_HOSTNAME}')." >&2
  exit 1
fi

DRY_RUN=0
if [[ "${1:-}" == "--dry-run" ]]; then
  DRY_RUN=1
fi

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

if [[ "${DRY_RUN}" == "1" ]]; then
  echo "[dry-run] OPENWRT_VER=${OPENWRT_VER}"
  echo "[dry-run] IB_URL=${IB_URL}"
  echo "[dry-run] USE_UPX=${USE_UPX}"
  echo "[dry-run] KEEP_WIFI=${KEEP_WIFI}"
  echo "[dry-run] WITH_MDNS=${WITH_MDNS}"
  echo "[dry-run] UCI_HOSTNAME=${UCI_HOSTNAME}"
  echo "[dry-run] PACKAGES=${PACKAGES}"
  echo "[dry-run] first-boot script ${FIRST_BOOT_SCRIPT}:"
  first_boot_script | sed 's/^/[dry-run]   /'
  exit 0
fi

mkdir -p "${WORK_DIR}/files/usr/bin" "${WORK_DIR}/files/etc/init.d" "${WORK_DIR}/files/etc/uci-defaults"

echo "==> Building tiiny-bridge-mips (GOARCH=mips GOMIPS=softfloat)..."
if command -v go >/dev/null 2>&1; then
  (cd "${SCRIPT_DIR}" && CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o "${WORK_DIR}/files/usr/bin/tiiny-bridge" .)
elif command -v podman >/dev/null 2>&1; then
  podman run --rm --no-hosts -v "${SCRIPT_DIR}:/src:Z" -w /src docker.io/library/golang:1.22-alpine \
    sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o /src/openwrt-build/files/usr/bin/tiiny-bridge .'
elif command -v docker >/dev/null 2>&1; then
  docker run --rm -v "${SCRIPT_DIR}:/src" -w /src golang:1.22-alpine \
    sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o /src/openwrt-build/files/usr/bin/tiiny-bridge .'
else
  echo "Error: neither go, podman, nor docker found." >&2
  exit 1
fi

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

