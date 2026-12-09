#!/bin/sh
# Read-only OpenWrt pre-LAN firewall & listener preflight check (G-BLOCK 7).
# Run on the router via SSH before plugging WAN into the main network:
#   sh preflight.sh
set -eu

FAIL=0

echo "=== 1. Checking WAN firewall rules (ports 11435, 80, 5555, 39217, 39218 must NOT be open on wan) ==="
if command -v uci >/dev/null 2>&1; then
    WAN_RULES="$(uci show firewall 2>/dev/null | grep -E "src='wan'|dest_port=" || true)"
    for port in 11435 80 5555 39217 39218; do
        if uci show firewall 2>/dev/null | grep -B2 -A4 "dest_port='.*$port" | grep -q "src='wan'"; then
            echo "FAIL: firewall rule exposes port $port on wan!" >&2
            FAIL=1
        fi
    done
    WAN_INPUT="$(uci -q get firewall.@zone[1].input || true)"
    echo "WAN zone input policy: ${WAN_INPUT:-unknown}"
    if [ "$WAN_INPUT" = "ACCEPT" ]; then
        echo "FAIL: WAN zone input policy is ACCEPT (must be REJECT or DROP)!" >&2
        FAIL=1
    fi
else
    echo "WARN: uci not found (not running on OpenWrt); skipping UCI firewall check."
fi

echo "=== 2. Checking /etc/tiiny-bridge/secrets.env permissions ==="
if [ -f /etc/tiiny-bridge/secrets.env ]; then
    ls -l /etc/tiiny-bridge/secrets.env
else
    echo "INFO: /etc/tiiny-bridge/secrets.env not created yet."
fi

echo "=== 3. Checking listening sockets (netstat -lnp) ==="
if command -v netstat >/dev/null 2>&1; then
    netstat -lnp 2>/dev/null | grep -E ":11435|:80|:5555|:39217|:39218" || echo "No bridge ports listening yet."
elif command -v ss >/dev/null 2>&1; then
    ss -lnptuw 2>/dev/null | grep -E ":11435|:80|:5555|:39217|:39218" || echo "No bridge ports listening yet."
fi

echo "=== 4. Checking Tiiny isolation (Part R4) ==="
echo "INFO: Connect Tiiny via USB (/30) or isolated SSID; ensure LAN/WAN cannot reach Tiiny :9891 directly."

if [ "$FAIL" -ne 0 ]; then
    echo "PREFLIGHT FAILED: fix WAN firewall rules before connecting to LAN/WAN!" >&2
    exit 1
fi
echo "PREFLIGHT OK"

