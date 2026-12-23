#!/bin/sh
# Install tiiny-bridge-local for one Linux computer (no router, no second PC).
#
# Usage:
#   scripts/install-local.sh                 build and install for this user
#   scripts/install-local.sh --start         also enable and start the user unit
#   scripts/install-local.sh --device-ip IP  set the Tiiny USB address
#   scripts/install-local.sh --port N        loopback port (default 11435)
#   scripts/install-local.sh --dry-run       print the steps, change nothing
#   scripts/install-local.sh --uninstall     remove the files (keeps settings)
#   scripts/install-local.sh --uninstall --purge
#                                            also remove local.env
#
# Installs the binary in ~/.local/libexec/tiiny-bridge-local, the management
# command in ~/.local/bin/tiiny-bridge-local, settings in
# ~/.config/tiiny-bridge/local.env and a systemd --user unit.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PREFIX="$HOME/.local/bin"
LIBEXEC="$HOME/.local/libexec"
CONF_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/tiiny-bridge"
CONF="$CONF_DIR/local.env"
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
UNIT="$UNIT_DIR/tiiny-bridge-local.service"
STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/tiiny-bridge"
PORT=11435
PORT_SET=0
DEVICE_IP=""
START=0
UNINSTALL=0
PURGE=0
DRY=0

usage() {
    sed -n '2,18s/^# \{0,1\}//p' "$0"
}

die() { echo "install-local: $*" >&2; exit 1; }
need_arg() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"; }
say() { echo "==> $*"; }

while [ $# -gt 0 ]; do
    case "$1" in
        --prefix) need_arg "$@"; PREFIX="$2"; shift ;;
        --device-ip) need_arg "$@"; DEVICE_IP="$2"; shift ;;
        --port) need_arg "$@"; PORT="$2"; PORT_SET=1; shift ;;
        --start) START=1 ;;
        --uninstall) UNINSTALL=1 ;;
        --purge) PURGE=1 ;;
        --dry-run) DRY=1 ;;
        -h | --help) usage; exit 0 ;;
        *) usage >&2; die "unknown option: $1" ;;
    esac
    shift
done

case "$PORT" in '' | *[!0-9]*) die "--port must be a number" ;; esac
[ "$PURGE" = 0 ] || [ "$UNINSTALL" = 1 ] || die "--purge needs --uninstall"
case "$DEVICE_IP" in
    '') ;;
    *[!0-9.]*) die "--device-ip must be a plain IPv4 address" ;;
esac

have_systemd() {
    command -v systemctl > /dev/null 2>&1 && systemctl --user show-environment > /dev/null 2>&1
}

write_file() {
    dest="$1" mode="$2"
    if [ "$DRY" = 1 ]; then echo "+ write $dest (mode $mode)"; return 0; fi
    (umask 077 && cat > "$dest.tmp")
    chmod "$mode" "$dest.tmp"
    mv -f "$dest.tmp" "$dest"
}

env_template() {
    printf '%s\n' \
        "# tiiny-bridge-local settings: one Linux computer, loopback only." \
        "# Mode 0600. Loaded as environment by systemd and the command wrapper." \
        "BRIDGE_LISTEN=127.0.0.1:$PORT" \
        "TIINY_RESPONSES_MODE=translate" \
        "BRIDGE_LOG_LEVEL=info" \
        "TIINY_STATE_DIR=$STATE_DIR"
    if [ -n "$DEVICE_IP" ]; then
        printf '%s\n' "TIINY_DEVICE_IP=$DEVICE_IP" "TIINY_OPENAI_UPSTREAM=http://$DEVICE_IP/v1"
    else
        printf '%s\n' \
            "# The Tiiny OpenAI API; the name must resolve to the Tiiny USB address." \
            "# Or set --device-ip IP / TIINY_OPENAI_UPSTREAM=http://<ip>/v1." \
            "TIINY_OPENAI_UPSTREAM=http://openai.api.tiiny/v1"
    fi
    cat <<'EOF'
# Optional overrides:
#TIINY_ANTHROPIC_UPSTREAM=http://172.27.3.45
#TIINY_OLLAMA_UPSTREAM=http://172.27.3.45:9891
#BRIDGE_AUTH_TOKEN=
EOF
}

# set_conf replaces KEY=... or appends KEY=VAL to the settings file.
set_conf() {
    key="$1" val="$2"
    [ -f "$CONF" ] || return 0
    if [ "$DRY" = 1 ]; then echo "+ set $key in $CONF"; return 0; fi
    tmp="$CONF.tmp"
    awk -v k="$key" -v v="$val" '
        BEGIN { done = 0 }
        index($0, k "=") == 1 { print k "=" v; done = 1; next }
        { print }
        END { if (!done) print k "=" v }
    ' "$CONF" > "$tmp"
    chmod 600 "$tmp"
    mv -f "$tmp" "$CONF"
}

unit_text() {
    cat <<EOF
[Unit]
Description=Tiiny Bridge Local (one computer, loopback WebUI)
After=network-online.target

[Service]
Type=simple
EnvironmentFile=-$CONF
ExecStart=$LIBEXEC/tiiny-bridge-local
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
EOF
}

# A service that is already running keeps the old binary, port and settings;
# "enable --now" does not restart it.
restart_hint() {
    systemctl --user is-active --quiet tiiny-bridge-local.service || return 0
    say "The service is running with the old version and settings; apply the new ones with: tiiny-bridge-local restart"
}

install_all() {
    [ -f "$ROOT/scripts/build-local.sh" ] || die "build-local.sh is missing"
    say "Building tiiny-bridge-local for Linux"
    if [ "$DRY" = 1 ]; then
        echo "+ sh $ROOT/scripts/build-local.sh --out <temp>"
        echo "+ install -m 0755 <binary> $LIBEXEC/tiiny-bridge-local"
        echo "+ install -m 0755 $ROOT/scripts/tiiny-bridge-local $PREFIX/tiiny-bridge-local"
        write_file "$CONF" 600 < /dev/null
        write_file "$UNIT" 644 < /dev/null
        echo "+ systemctl --user daemon-reload"
        [ "$START" = 0 ] || echo "+ systemctl --user enable --now tiiny-bridge-local.service"
        return 0
    fi
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    sh "$ROOT/scripts/build-local.sh" --out "$stage" > /dev/null || die "the build failed"
    mkdir -p "$PREFIX" "$LIBEXEC" "$CONF_DIR" "$UNIT_DIR"
    install -m 0755 "$stage/tiiny-bridge-local" "$LIBEXEC/tiiny-bridge-local"
    install -m 0755 "$ROOT/scripts/tiiny-bridge-local" "$PREFIX/tiiny-bridge-local"
    if [ -f "$CONF" ]; then
        chmod 600 "$CONF"
        say "Settings kept: $CONF"
        [ "$PORT_SET" = 0 ] || set_conf BRIDGE_LISTEN "127.0.0.1:$PORT"
        if [ -n "$DEVICE_IP" ]; then
            set_conf TIINY_DEVICE_IP "$DEVICE_IP"
            set_conf TIINY_OPENAI_UPSTREAM "http://$DEVICE_IP/v1"
        fi
    else
        env_template | write_file "$CONF" 600
        say "Settings: $CONF"
    fi
    unit_text | write_file "$UNIT" 644
    say "Installed: $PREFIX/tiiny-bridge-local"
    if have_systemd; then
        systemctl --user daemon-reload
        restart_hint
        if [ "$START" = 1 ]; then
            systemctl --user enable --now tiiny-bridge-local.service
            say "Service enabled and started"
        fi
    elif [ "$START" = 1 ]; then
        die "systemd --user is not available; run 'tiiny-bridge-local' in the foreground"
    else
        echo "note: systemd --user is not available; run 'tiiny-bridge-local' in the foreground"
    fi
}

uninstall_all() {
    if have_systemd && [ "$DRY" = 0 ]; then
        systemctl --user disable --now tiiny-bridge-local.service > /dev/null 2>&1 || true
    fi
    for f in "$PREFIX/tiiny-bridge-local" "$LIBEXEC/tiiny-bridge-local" "$UNIT"; do
        if [ "$DRY" = 1 ]; then echo "+ rm -f $f"; else rm -f "$f"; fi
    done
    if have_systemd && [ "$DRY" = 0 ]; then systemctl --user daemon-reload || true; fi
    if [ "$PURGE" = 1 ]; then
        if [ "$DRY" = 1 ]; then echo "+ rm -f $CONF"; else rm -f "$CONF"; fi
    else
        echo "kept $CONF (use --purge to remove it)"
    fi
    echo "kept state in $STATE_DIR"
}

summary() {
    echo
    if [ "$DRY" = 1 ]; then echo "Dry run: nothing was changed."; return 0; fi
    echo "Manage it with:"
    echo "  tiiny-bridge-local start     # or: tiiny-bridge-local   (foreground)"
    echo "  tiiny-bridge-local status    # WebUI URL and health"
    echo "  tiiny-bridge-local logs"
    echo "  tiiny-bridge-local config    # edit settings"
    echo "  tiiny-bridge-local uninstall # through scripts/install-local.sh --uninstall"
    # The address in the settings, which a rerun without --port keeps.
    echo "WebUI: $(sh "$ROOT/scripts/tiiny-bridge-local" url) (on this computer)"
}

if [ "$UNINSTALL" = 1 ]; then
    uninstall_all
else
    install_all
fi
summary
