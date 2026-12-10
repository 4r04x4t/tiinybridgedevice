#!/usr/bin/env bash
# Configure Direct PC-to-Router Ethernet networking and/or local domain aliases in /etc/hosts.
set -euo pipefail

ROUTER_IP="192.168.1.250"
PC_IP="192.168.1.10/24"
IFACE=""
DOMAIN="tiiny.local"
HOSTS_FILE="/etc/hosts"
TIINYOS_HOSTS=0
APPLY_HOSTS=0
APPLY_NET=0
DRY_RUN=0

usage() {
  cat <<'EOF'
Usage: setup-direct-lan-pc.sh [options]
  --router-ip <ip>       Router static LAN IP (default: 192.168.1.250)
  --pc-ip <cidr>         PC Ethernet static IP/mask (default: 192.168.1.10/24)
  --iface <eth_iface>    PC Ethernet interface (required with --apply-net)
  --domain <base_domain> Base domain for Host-based dispatch (default: tiiny.local)
  --hosts-file <path>    Target hosts file (default: /etc/hosts)
  --tiinyos-hosts        Also add openai.api.tiiny / anthropic.api.tiiny / ollama.api.tiiny
  --apply-hosts          Idempotently update # BEGIN tiiny-bridge block in --hosts-file
  --apply-net            Apply --pc-ip to --iface using iproute2
  --dry-run              Print planned configuration and exit without changes
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --router-ip) ROUTER_IP="$2"; shift 2 ;;
    --pc-ip) PC_IP="$2"; shift 2 ;;
    --iface) IFACE="$2"; shift 2 ;;
    --domain) DOMAIN="$2"; shift 2 ;;
    --hosts-file) HOSTS_FILE="$2"; shift 2 ;;
    --tiinyos-hosts) TIINYOS_HOSTS=1; shift ;;
    --apply-hosts) APPLY_HOSTS=1; shift ;;
    --apply-net) APPLY_NET=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

EXTRA_TIINYOS_HOSTS=""
if [[ "${TIINYOS_HOSTS}" == "1" ]]; then
  EXTRA_TIINYOS_HOSTS=" openai.api.tiiny anthropic.api.tiiny ollama.api.tiiny"
fi

HOSTS_BLOCK="# BEGIN tiiny-bridge
${ROUTER_IP} tiiny-bridge.local tiiny-bridge.lan openai.${DOMAIN} anthropic.${DOMAIN} ollama.${DOMAIN} auth.${DOMAIN} wifi.${DOMAIN} vault.${DOMAIN} connector.${DOMAIN}${EXTRA_TIINYOS_HOSTS}
# END tiiny-bridge"

if [[ "${DRY_RUN}" == "1" ]] || { [[ "${APPLY_HOSTS}" == "0" ]] && [[ "${APPLY_NET}" == "0" ]]; }; then
  echo "=== Planned /etc/hosts block (${HOSTS_FILE}) ==="
  printf '%s\n\n' "${HOSTS_BLOCK}"
  echo "=== Point-to-Point Ethernet command (run on PC if needed) ==="
  echo "sudo ip addr replace ${PC_IP} dev ${IFACE:-<eth_iface>} && sudo ip link set ${IFACE:-<eth_iface>} up"
  echo "=== Bridge endpoint URLs ==="
  echo "OpenAI/Codex : http://openai.${DOMAIN}:11435/v1"
  echo "Anthropic    : http://anthropic.${DOMAIN}:11435"
  echo "Ollama       : http://ollama.${DOMAIN}:11435"
  exit 0
fi

if [[ "${APPLY_HOSTS}" == "1" ]]; then
  # Build the new content in a temp file, then write it INTO the existing hosts file.
  # Replacing the file (mv) would leave it with mktemp's 0600 mode and without its owner
  # and SELinux label, so normal users could no longer resolve names.
  TMP_FILE="$(mktemp)"
  trap 'rm -f "${TMP_FILE}"' EXIT
  if [[ -f "${HOSTS_FILE}" ]]; then
    cp -p "${HOSTS_FILE}" "${HOSTS_FILE}.tiiny-bridge.bak"
    awk '
      /^# BEGIN tiiny-bridge$/ { skip=1; next }
      /^# END tiiny-bridge$/ { skip=0; next }
      !skip { print }
    ' "${HOSTS_FILE}" > "${TMP_FILE}"
  fi
  printf '%s\n' "${HOSTS_BLOCK}" >> "${TMP_FILE}"
  cat "${TMP_FILE}" > "${HOSTS_FILE}"
  echo "Updated ${HOSTS_FILE} with tiiny-bridge local domain entries."
fi

if [[ "${APPLY_NET}" == "1" ]]; then
  if [[ -z "${IFACE}" ]]; then
    echo "Error: --iface is required when --apply-net is specified." >&2
    exit 1
  fi
  ip addr replace "${PC_IP}" dev "${IFACE}"
  ip link set "${IFACE}" up
  echo "Configured ${PC_IP} on ${IFACE}."
fi

