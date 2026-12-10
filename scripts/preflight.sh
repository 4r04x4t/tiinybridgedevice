#!/bin/sh
# Read-only OpenWrt pre-LAN firewall & listener preflight check (G-BLOCK 7).
# Run on the router via SSH before plugging WAN into the main network:
#   sh preflight.sh
# It reads the UCI firewall configuration only (not hand-written nft/iptables rules) and
# fails closed: when the firewall state cannot be read, the result is a failure.
# Environment: WAN_ZONE (default "wan"), TIINY_SECRETS_FILE (default /etc/tiiny-bridge/secrets.env).
set -eu

PORTS="11435 80 5555 39217 39218"
WAN_ZONE="${WAN_ZONE:-wan}"
SECRETS_FILE="${TIINY_SECRETS_FILE:-/etc/tiiny-bridge/secrets.env}"
FAIL=0

fail() {
    echo "FAIL: $1" >&2
    FAIL=1
}

# firewall_findings parses "uci show firewall" and prints one line per finding:
#   POLICY <input policy of the wan zone, or "unknown">
#   RULE <section> <port|all>            an ACCEPT rule with src=wan (or src=*)
#   REDIRECT <section> <port> <dest_ip>  a DNAT port forward from wan (dest_ip "-" = the router)
firewall_findings() {
    awk -v wan="$WAN_ZONE" -v ports="$PORTS" '
    function unquote(v) { gsub(/\047/, "", v); return v }
    function hits(spec, port,    n, parts, i, lo, hi, r) {
        n = split(spec, parts, /[ ,]+/)
        for (i = 1; i <= n; i++) {
            if (parts[i] == "") continue
            split(parts[i], r, /[-:]/)
            lo = r[1] + 0; hi = (r[2] == "" ? lo : r[2] + 0)
            if (port + 0 >= lo && port + 0 <= hi) return 1
        }
        return 0
    }
    function carries_ports(proto) { return proto == "" || proto ~ /tcp|udp|all/ }
    /^firewall\./ {
        eq = index($0, "=")
        key = substr($0, 10, eq - 10); val = unquote(substr($0, eq + 1))
        dot = index(key, ".")
        if (dot == 0) { type[key] = val; order[++count] = key; next }
        opt[substr(key, 1, dot - 1), substr(key, dot + 1)] = val
    }
    END {
        np = split(ports, plist, " ")
        policy = ""
        for (i = 1; i <= count; i++) {
            s = order[i]
            if (type[s] == "defaults") defaults = opt[s, "input"]
            if (type[s] == "zone" && opt[s, "name"] == wan) { found = 1; policy = opt[s, "input"] }
        }
        if (found && policy == "") policy = defaults
        print "POLICY " (found && policy != "" ? policy : "unknown")
        for (i = 1; i <= count; i++) {
            s = order[i]
            if (opt[s, "enabled"] == "0") continue
            from_wan = (opt[s, "src"] == wan || opt[s, "src"] == "*")
            if (!from_wan || !carries_ports(opt[s, "proto"])) continue
            if (type[s] == "rule" && toupper(opt[s, "target"]) == "ACCEPT") {
                if (opt[s, "dest_port"] == "") { print "RULE " s " all"; continue }
                for (p = 1; p <= np; p++)
                    if (hits(opt[s, "dest_port"], plist[p])) print "RULE " s " " plist[p]
            }
            if (type[s] == "redirect" && toupper(opt[s, "target"]) != "SNAT") {
                spec = (opt[s, "dest_port"] != "" ? opt[s, "dest_port"] : opt[s, "src_dport"])
                ip = (opt[s, "dest_ip"] != "" ? opt[s, "dest_ip"] : "-")
                for (p = 1; p <= np; p++)
                    if (hits(spec, plist[p])) print "REDIRECT " s " " plist[p] " " ip
            }
        }
    }'
}

# is_own_address: a port forward only exposes the bridge when it points at this router.
# When the router addresses cannot be listed, assume it does (fail closed).
is_own_address() {
    [ "$1" = "-" ] && return 0
    command -v ip >/dev/null 2>&1 || return 0
    ip addr 2>/dev/null | grep -qF "inet $1/"
}

check_firewall() {
    if ! command -v uci >/dev/null 2>&1; then
        fail "uci not found: firewall state is unknown (run this on the OpenWrt router)."
        return 0
    fi
    if ! STATE="$(uci show firewall 2>/dev/null)" || [ -z "$STATE" ]; then
        fail "cannot read the UCI firewall configuration: firewall state is unknown."
        return 0
    fi
    printf '%s\n' "$STATE" | firewall_findings | while read -r kind a b c; do
        case "$kind" in
            POLICY)
                echo "WAN zone ($WAN_ZONE) input policy: $a"
                case "$a" in
                    REJECT|DROP) ;;
                    unknown) echo "FAIL: no firewall zone named '$WAN_ZONE' with a known input policy." >&2; echo 1 ;;
                    *) echo "FAIL: WAN zone input policy is $a (must be REJECT or DROP)." >&2; echo 1 ;;
                esac ;;
            RULE)
                echo "FAIL: firewall rule $a accepts port $b from $WAN_ZONE." >&2; echo 1 ;;
            REDIRECT)
                if is_own_address "$c"; then
                    echo "FAIL: port forward $a exposes bridge port $b from $WAN_ZONE." >&2; echo 1
                else
                    echo "INFO: port forward $a sends port $b from $WAN_ZONE to $c (not this router)."
                fi ;;
        esac
    done > "$RESULT"
    if grep -qx 1 "$RESULT"; then
        FAIL=1
    fi
    grep -vx 1 "$RESULT" || true
}

check_secrets_file() {
    if [ ! -e "$SECRETS_FILE" ]; then
        echo "INFO: $SECRETS_FILE not created yet."
        return 0
    fi
    listing="$(ls -ln "$SECRETS_FILE")"
    echo "$listing"
    case "$listing" in
        -rw-------*) ;;
        *) fail "$SECRETS_FILE must be a regular file with mode 600 (chmod 600 $SECRETS_FILE)." ;;
    esac
}

RESULT="$(mktemp)"
trap 'rm -f "$RESULT"' EXIT INT TERM

echo "=== 1. Checking WAN firewall rules (ports $PORTS must NOT be open on $WAN_ZONE) ==="
check_firewall

echo "=== 2. Checking $SECRETS_FILE permissions ==="
check_secrets_file

echo "=== 3. Checking listening sockets (netstat -lnp) ==="
if command -v netstat >/dev/null 2>&1; then
    netstat -lnp 2>/dev/null | grep -E ":11435|:80|:5555|:39217|:39218" || echo "No bridge ports listening yet."
elif command -v ss >/dev/null 2>&1; then
    ss -lnptuw 2>/dev/null | grep -E ":11435|:80|:5555|:39217|:39218" || echo "No bridge ports listening yet."
fi

echo "=== 4. Checking Tiiny isolation (Part R4) ==="
echo "INFO: Connect Tiiny via USB (/30) or isolated SSID; ensure LAN/WAN cannot reach Tiiny :9891 directly."

if [ "$FAIL" -ne 0 ]; then
    echo "PREFLIGHT FAILED: fix the findings above before connecting to LAN/WAN!" >&2
    exit 1
fi
echo "PREFLIGHT OK"
