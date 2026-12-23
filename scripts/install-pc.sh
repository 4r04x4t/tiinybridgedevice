#!/bin/bash
# Install tiiny-bridge on a Linux PC (see docs/pc-setup.md).
#   mode A: client of the bridge on the router (CLI, MCP entry, optional hook)
#   mode B: --local-bridge, the bridge itself runs on this PC as a systemd
#           --user service against the Tiiny on this PC's USB.
# Idempotent: running it again rebuilds the binary and keeps the token, the
# env file and the unit unless they are missing. --dry-run changes nothing.
# The token is never printed and never placed on a command line.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CONF_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/tiiny-bridge"
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
UNIT_NAME="tiiny-bridge.service"
GO_IMAGE="docker.io/library/golang:1.22-alpine"

PREFIX="$HOME/.local/bin"
ROUTER="root@192.168.1.1"
ROUTER_SET=0
TOKEN_SRC=""
NO_TOKEN=0
HOOK=""
NO_MCP=0
MCP_URL=""
LOCAL_BRIDGE=0
START=0
UNINSTALL=0
PURGE=0
DRY=0
DONE_LINES=""

usage() {
    cat <<'EOF'
Usage: scripts/install-pc.sh [options]

Builds tiiny-bridge from this repository for this PC and sets it up.

  --prefix DIR        install the binary into DIR (default ~/.local/bin)
  --router USER@HOST  copy the token from this router over ssh
                      (default root@192.168.1.1)
  --token-file PATH   copy the token from PATH instead of the router
  --no-token          do not set up ~/.config/tiiny-bridge/token
  --url URL           bridge URL handed to "mcp-sync --url"
  --no-mcp            do not run mcp-sync (no Claude Code MCP entry)
  --hook / --no-hook  install (or not) the Claude Code SessionStart hook
                      that runs mcp-sync; asked on a terminal, default no
  --local-bridge      mode B: install a systemd --user unit that runs the
                      bridge on 127.0.0.1:11435 against the Tiiny on USB,
                      settings in ~/.config/tiiny-bridge/env
  --start             with --local-bridge: enable and start the unit
  --uninstall         remove the binary, the hook and the user unit
  --purge             with --uninstall: also remove the token, the env
                      file and mcp-sync.json
  --dry-run           print every step, change nothing
  -h, --help          this help
EOF
}

die() { echo "install-pc: $*" >&2; exit 1; }
say() { echo "==> $*"; }
warn() { echo "warning: $*" >&2; }
note_done() { DONE_LINES="${DONE_LINES}  - $*
"; }

# run prints the command; it runs it unless --dry-run.
run() {
    echo "+ $*"
    [ "$DRY" = 1 ] || "$@"
}

is_tty() { [ -t 0 ] && [ -t 1 ]; }

# ask <question> <default y|n>: yes/no on a terminal, the default otherwise.
ask() {
    local answer
    if ! is_tty; then [ "$2" = y ]; return; fi
    printf '%s [%s] ' "$1" "$([ "$2" = y ] && echo Y/n || echo y/N)"
    read -r answer || answer=""
    case "${answer:-$2}" in y | Y | yes) return 0 ;; *) return 1 ;; esac
}

need_arg() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"; }

parse_args() {
    while [ $# -gt 0 ]; do
        case "$1" in
            --prefix) need_arg "$@"; PREFIX="$2"; shift ;;
            --router) need_arg "$@"; ROUTER="$2"; ROUTER_SET=1; shift ;;
            --token-file) need_arg "$@"; TOKEN_SRC="$2"; shift ;;
            --url) need_arg "$@"; MCP_URL="$2"; shift ;;
            --no-token) NO_TOKEN=1 ;;
            --no-mcp) NO_MCP=1 ;;
            --hook) HOOK=yes ;;
            --no-hook) HOOK=no ;;
            --local-bridge) LOCAL_BRIDGE=1 ;;
            --start) START=1 ;;
            --uninstall) UNINSTALL=1 ;;
            --purge) PURGE=1 ;;
            --dry-run) DRY=1 ;;
            -h | --help) usage; exit 0 ;;
            *) usage >&2; die "unknown option: $1" ;;
        esac
        shift
    done
    [ "$PURGE" = 0 ] || [ "$UNINSTALL" = 1 ] || die "--purge needs --uninstall"
    [ "$START" = 0 ] || [ "$LOCAL_BRIDGE" = 1 ] || die "--start needs --local-bridge"
}

BIN() { echo "$PREFIX/tiiny-bridge"; }

# ---- build -----------------------------------------------------------------

go_mod_version() { sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$ROOT/go-bridge/go.mod" | head -n 1; }

# version_ge <have> <want>: dotted numeric comparison.
version_ge() {
    local IFS=. i a b
    read -r -a a <<< "$1"
    read -r -a b <<< "$2"
    for i in 0 1 2; do
        [ "${a[i]:-0}" -gt "${b[i]:-0}" ] && return 0
        [ "${a[i]:-0}" -lt "${b[i]:-0}" ] && return 1
    done
    return 0
}

local_go_ok() {
    local have
    command -v go > /dev/null 2>&1 || return 1
    have="$(go version 2>/dev/null | sed -n 's/.* go\([0-9][0-9.]*\).*/\1/p')"
    [ -n "$have" ] && version_ge "$have" "$(go_mod_version)"
}

container_tool() {
    if command -v podman > /dev/null 2>&1; then echo podman
    elif command -v docker > /dev/null 2>&1; then echo docker
    else return 1; fi
}

host_goarch() {
    case "$(uname -m)" in
        x86_64 | amd64) echo amd64 ;;
        aarch64 | arm64) echo arm64 ;;
        armv7*) echo arm ;;
        i?86) echo 386 ;;
        *) die "unsupported CPU: $(uname -m)" ;;
    esac
}

build_binary() {
    local out="$1" tool
    if local_go_ok; then
        say "Building with the local go"
        (cd "$ROOT/go-bridge" && run env CGO_ENABLED=0 go build -ldflags="-s -w" -o "$out" .)
        return
    fi
    tool="$(container_tool)" || die "need go >= $(go_mod_version), podman or docker"
    say "Building in $GO_IMAGE with $tool"
    run "$tool" run --rm --no-hosts -v "$ROOT:/repo:ro,Z" -v "$(dirname "$out"):/out:Z" \
        -w /repo/go-bridge -e CGO_ENABLED=0 -e GOOS=linux -e GOARCH="$(host_goarch)" \
        "$GO_IMAGE" go build -ldflags="-s -w" -o /out/tiiny-bridge .
}

install_binary() {
    local stage
    if [ "$DRY" = 1 ]; then
        build_binary "$PREFIX/.tiiny-bridge-build/tiiny-bridge"
        echo "+ install -m 0755 <built binary> $(BIN)"
        return
    fi
    mkdir -p "$PREFIX"
    stage="$(mktemp -d "$PREFIX/.tiiny-bridge-build.XXXXXX")"
    if ! build_binary "$stage/tiiny-bridge" || [ ! -s "$stage/tiiny-bridge" ]; then
        rm -rf "$stage"
        die "the build failed or left no binary"
    fi
    run install -m 0755 "$stage/tiiny-bridge" "$(BIN)"
    rm -rf "$stage"
    note_done "binary: $(BIN)"
    case ":$PATH:" in *":$PREFIX:"*) ;; *) warn "$PREFIX is not on PATH; add it to your shell profile" ;; esac
}

# ---- token -----------------------------------------------------------------

# The command from the docs. It sources the file as the router's init script
# does, so quotes and escaped characters of the token are undone.
ROUTER_READ='. /etc/tiiny-bridge/secrets.env && printf "%s\n" "$BRIDGE_AUTH_TOKEN"'

# fetch_token <dest>: the token into dest (0600, no trailing newline).
fetch_token() {
    local tmp="$1.tmp"
    (
        umask 077
        if [ -n "$TOKEN_SRC" ]; then
            [ -r "$TOKEN_SRC" ] || exit 3
            tr -d '\r\n' < "$TOKEN_SRC" > "$tmp"
        else
            ssh "$ROUTER" "$ROUTER_READ" < /dev/null | tr -d '\r\n' > "$tmp"
        fi
    ) || { rm -f "$tmp"; return 1; }
    [ -s "$tmp" ] || { rm -f "$tmp"; return 1; }
    chmod 600 "$tmp"
    mv -f "$tmp" "$1"
}

want_token_copy() {
    [ -n "$TOKEN_SRC" ] && return 0
    if is_tty; then ask "Copy the bridge token from $ROUTER over ssh?" y; return; fi
    [ "$ROUTER_SET" = 1 ]
}

setup_token() {
    local dest="$CONF_DIR/token" from
    [ "$NO_TOKEN" = 0 ] || { say "Token: skipped (--no-token)"; return 0; }
    if [ -f "$dest" ]; then
        run chmod 600 "$dest"
        note_done "token: $dest (kept)"
        return 0
    fi
    if ! want_token_copy; then
        warn "no token; copy it later with --router or --token-file (see docs/pc-setup.md)"
        return 0
    fi
    from="${TOKEN_SRC:-ssh $ROUTER /etc/tiiny-bridge/secrets.env}"
    say "Token: copying from $from (not printed)"
    run mkdir -p "$CONF_DIR"
    run chmod 700 "$CONF_DIR"
    [ "$DRY" = 1 ] && { echo "+ write $dest (mode 0600, value not shown)"; return 0; }
    fetch_token "$dest" || die "could not read a token from $from"
    note_done "token: $dest (0600)"
}

# ---- MCP -------------------------------------------------------------------

want_hook() {
    case "$HOOK" in
        yes) return 0 ;;
        no) return 1 ;;
    esac
    ask "Install the Claude Code SessionStart hook that keeps the MCP entry fresh?" n
}

setup_mcp() {
    local args=()
    [ "$NO_MCP" = 0 ] || { say "MCP: skipped (--no-mcp)"; return 0; }
    [ -z "$MCP_URL" ] || args=(--url "$MCP_URL")
    say "MCP: registering the bridge with Claude Code"
    if run "$(BIN)" --cli mcp-sync ${args[@]+"${args[@]}"}; then
        note_done "Claude Code MCP entry \"tiiny\" (mcp-sync)"
    else
        warn "mcp-sync failed; run \"tiiny-bridge --cli mcp-sync\" when the bridge is reachable"
    fi
    if want_hook; then
        run "$(BIN)" --cli mcp-sync --install-hook && note_done "Claude Code SessionStart hook (mcp-sync)" ||
            warn "could not install the hook"
    fi
}

# ---- mode B: bridge on this PC ---------------------------------------------

env_template() {
    cat <<'EOF'
# tiiny-bridge settings for the bridge on this PC (systemd --user unit).
# Mode 0600. Same names as /etc/tiiny-bridge.env of go-bridge/tiiny-bridge.service
# and docs/CONFIGURATION.md. No secrets are written here by the installer.
#
# Listen on loopback only. A non-loopback address needs BRIDGE_AUTH_TOKEN.
BRIDGE_LISTEN=127.0.0.1:11435
#
# The Tiiny's OpenAI API over the USB link (CDC-NCM). openai.api.tiiny must
# resolve to the Tiiny's USB address (see go-bridge/tiiny-interfaces.md), or
# put that address here, e.g. http://172.27.3.45/v1
TIINY_OPENAI_UPSTREAM=http://openai.api.tiiny/v1
#
# Optional: a bridge token for LAN clients (then also BRIDGE_LISTEN=0.0.0.0:11435).
#BRIDGE_AUTH_TOKEN=
#
# Optional: responses mode (default translate) and external MCP servers (default off).
#TIINY_RESPONSES_MODE=translate
#TIINY_EXT_MCP=off
EOF
}

unit_text() {
    cat <<EOF
[Unit]
Description=Tiiny Local Bridge (user service, Tiiny on this PC's USB)
After=network-online.target

[Service]
Type=simple
EnvironmentFile=-%h/.config/tiiny-bridge/env
ExecStart=$(BIN) --debug
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
EOF
}

write_file() {
    local dest="$1" mode="$2"
    if [ "$DRY" = 1 ]; then echo "+ write $dest (mode $mode)"; return 0; fi
    (umask 077 && cat > "$dest.tmp")
    chmod "$mode" "$dest.tmp"
    mv -f "$dest.tmp" "$dest"
}

setup_local_bridge() {
    local env="$CONF_DIR/env" unit="$UNIT_DIR/$UNIT_NAME"
    say "Local bridge (mode B): systemd --user unit"
    run mkdir -p "$CONF_DIR" "$UNIT_DIR"
    if [ -f "$env" ]; then
        run chmod 600 "$env"
        note_done "settings: $env (kept)"
    else
        env_template | write_file "$env" 600
        note_done "settings: $env (template, 0600)"
    fi
    unit_text | write_file "$unit" 644
    note_done "user unit: $unit"
    command -v systemctl > /dev/null 2>&1 || { warn "systemctl not found; start $(BIN) yourself"; return 0; }
    run systemctl --user daemon-reload
    if [ "$START" = 1 ]; then
        run systemctl --user enable --now "$UNIT_NAME"
        note_done "unit enabled and started"
    else
        echo "    start it with: systemctl --user enable --now $UNIT_NAME"
    fi
    print_system_unit_steps
}

print_system_unit_steps() {
    cat <<EOF
    A user unit reaches the Tiiny over the USB network link as any program
    does. Features that keep state under /etc/tiiny-bridge (for example the
    OpenWebUI account for hf.co pulls) need the system unit instead:
      sudo install -m 0755 $(BIN) /usr/local/bin/tiiny-bridge
      sudo install -m 0644 $ROOT/go-bridge/tiiny-bridge.service /etc/systemd/system/
      sudo systemctl daemon-reload && sudo systemctl enable --now tiiny-bridge
EOF
}

# ---- uninstall -------------------------------------------------------------

uninstall() {
    local unit="$UNIT_DIR/$UNIT_NAME" f
    say "Uninstalling tiiny-bridge from this PC"
    if [ -x "$(BIN)" ]; then
        run "$(BIN)" --cli mcp-sync --uninstall-hook || warn "could not remove the hook"
    fi
    if [ -f "$unit" ]; then
        if command -v systemctl > /dev/null 2>&1; then
            run systemctl --user disable --now "$UNIT_NAME" || true
        fi
        run rm -f "$unit"
        command -v systemctl > /dev/null 2>&1 && run systemctl --user daemon-reload || true
    fi
    run rm -f "$(BIN)"
    if [ "$PURGE" = 1 ]; then
        for f in token env mcp-sync.json; do run rm -f "$CONF_DIR/$f"; done
    else
        echo "    kept $CONF_DIR/token (use --purge to remove it)"
    fi
    echo "    the Claude Code entry stays; remove it with: claude mcp remove tiiny -s user"
}

summary() {
    echo
    if [ "$DRY" = 1 ]; then echo "Dry run: nothing was changed."; return; fi
    echo "Installed:"
    printf '%s' "${DONE_LINES:-  - nothing new
}"
    echo
    echo "Next, try:"
    if [ "$LOCAL_BRIDGE" = 1 ]; then
        echo "  tiiny-bridge --cli health"
    else
        echo "  tiiny-bridge --cli --url http://${ROUTER#*@}:11435 health"
        echo "  (or export TIINY_BRIDGE_URL=http://${ROUTER#*@}:11435 once)"
    fi
    echo "Guide: docs/pc-setup.md"
}

main() {
    parse_args "$@"
    if [ "$UNINSTALL" = 1 ]; then uninstall; summary; return; fi
    install_binary
    setup_token
    [ "$LOCAL_BRIDGE" = 0 ] || setup_local_bridge
    setup_mcp
    summary
}

main "$@"
