#!/bin/sh
# Offline tests for scripts/install-local.sh (POSIX shell).
# Stub go and systemctl are first on PATH, so nothing is compiled, no container
# starts and no systemd unit is touched. The stub go build writes a stub
# tiiny-bridge-local that logs its arguments.
set -eu
unset XDG_CONFIG_HOME XDG_STATE_HOME TIINY_STATE_DIR TIINY_BRIDGE_LOCAL_BIN

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
INSTALL="$ROOT/scripts/install-local.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
trap 'exit 130' INT TERM
FAILS=0

fail() { echo "FAIL: $*" >&2; FAILS=$((FAILS + 1)); }
pass() { echo "ok: $*"; }

expect_grep() {
    if grep -qF -- "$2" "$3"; then pass "$1"; else fail "$1 (missing: $2)"; fi
}

expect_no_grep() {
    if grep -qF -- "$2" "$3"; then fail "$1 (unexpected: $2)"; else pass "$1"; fi
}

expect_mode() {
    m="$(stat -c %a "$3" 2>/dev/null || echo missing)"
    if [ "$m" = "$2" ]; then pass "$1"; else fail "$1 (mode $m, want $2)"; fi
}

expect_count() {
    n="$(grep -c -- "$2" "$3" || true)"
    if [ "$n" = "$4" ]; then pass "$1"; else fail "$1 (count $n, want $4)"; fi
}

write_stub() {
    {
        printf '#!/bin/sh\n'
        printf 'echo "%s $*" >> "$STUB_LOG"\n' "$1"
        printf '%s\n' "$2"
    } > "$TMP/stubs/$1"
    chmod 0755 "$TMP/stubs/$1"
}

BRIDGE_STUB='#!/bin/sh
echo "tiiny-bridge-local $*" >> "$STUB_LOG"
exit 0'

make_stubs() {
    mkdir -p "$TMP/stubs"
    printf '%s\n' "$BRIDGE_STUB" > "$TMP/bridge-stub"
    write_stub go '[ "$1" = version ] && { echo "go version go${STUB_GO_VERSION:-1.22.5} linux/amd64"; exit 0; }
out=""; prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out="$a"; prev="$a"; done
[ -n "$out" ] && cp "'"$TMP"'/bridge-stub" "$out"
exit 0'
    write_stub systemctl 'if [ "$2" = is-active ] && [ "${STUB_ACTIVE:-1}" != 1 ]; then exit 3; fi
exit 0'
}

run_install() {
    name="$1"; shift
    mkdir -p "$TMP/$name/home"
    : > "$TMP/$name/calls"
    rc=0
    env HOME="$TMP/$name/home" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/$name/calls" \
        sh "$INSTALL" "$@" < /dev/null > "$TMP/$name/out" 2>&1 || rc=$?
    H="$TMP/$name/home"
    C="$H/.config/tiiny-bridge"
    ENV="$C/local.env"
    UNIT="$H/.config/systemd/user/tiiny-bridge-local.service"
    BIN="$H/.local/libexec/tiiny-bridge-local"
    CMD="$H/.local/bin/tiiny-bridge-local"
}

test_help() {
    run_install help --help
    [ "$rc" = 0 ] && pass "help: exit 0" || fail "help: exit $rc"
    for o in --device-ip --port --start --uninstall --purge --dry-run; do
        expect_grep "help: lists $o" "$o" "$TMP/help/out"
    done
    run_install bad --bogus
    [ "$rc" != 0 ] && pass "unknown option fails" || fail "unknown option exits 0"
    run_install badip --device-ip not-an-ip
    [ "$rc" != 0 ] && pass "bad device-ip fails" || fail "bad device-ip exits 0"
    run_install badport --port abc
    [ "$rc" != 0 ] && pass "bad port fails" || fail "bad port exits 0"
}

test_dry_run() {
    run_install dry --dry-run --device-ip 192.0.2.10 --start
    [ "$rc" = 0 ] && pass "dry-run: exit 0" || fail "dry-run: exit $rc"
    left="$(find "$H" -mindepth 1 | head -n 5)"
    [ -z "$left" ] && pass "dry-run: HOME unchanged" || fail "dry-run: created $left"
    for c in "go build" "systemctl --user enable"; do
        expect_no_grep "dry-run: $c not run" "$c" "$TMP/dry/calls"
    done
    for s in "+ sh " "install -m 0755" "local.env (mode 600)" "tiiny-bridge-local.service (mode 644)" "systemctl --user enable --now tiiny-bridge-local.service"; do
        expect_grep "dry-run: prints $s" "$s" "$TMP/dry/out"
    done
    expect_grep "dry-run: says nothing changed" "Dry run: nothing was changed." "$TMP/dry/out"
}

test_install() {
    run_install a
    [ "$rc" = 0 ] && pass "install: exit 0" || { fail "install: exit $rc"; cat "$TMP/a/out" >&2; }
    expect_mode "install: binary 0755" 755 "$BIN"
    expect_mode "install: command 0755" 755 "$CMD"
    expect_mode "install: settings 0600" 600 "$ENV"
    expect_mode "install: unit 0644" 644 "$UNIT"
    expect_grep "install: loopback listen" "BRIDGE_LISTEN=127.0.0.1:11435" "$ENV"
    expect_grep "install: upstream name" "TIINY_OPENAI_UPSTREAM=http://openai.api.tiiny/v1" "$ENV"
    expect_grep "install: per-user state" "TIINY_STATE_DIR=$H/.local/state/tiiny-bridge" "$ENV"
    expect_no_grep "install: no token in settings" "BRIDGE_AUTH_TOKEN=something" "$ENV"
    expect_grep "install: unit ExecStart" "ExecStart=$BIN" "$UNIT"
    expect_grep "install: unit EnvironmentFile" "EnvironmentFile=-$ENV" "$UNIT"
    expect_grep "install: go build ran" "go build" "$TMP/a/calls"
    expect_grep "install: daemon-reload ran" "systemctl --user daemon-reload" "$TMP/a/calls"
    expect_no_grep "install: no start without --start" "enable --now" "$TMP/a/calls"
    expect_grep "install: summary WebUI" "WebUI: http://127.0.0.1:11435/" "$TMP/a/out"
    # The wrapper runs the installed binary with the flag it was given.
    : > "$TMP/a/calls"
    env HOME="$H" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/a/calls" "$CMD" version > "$TMP/a/wrap.out" 2>&1 || fail "wrapper version: exit $?"
    expect_grep "wrapper: version passes --version to the binary" "tiiny-bridge-local --version" "$TMP/a/calls"
    # Bare start with an active service prints a hint instead of exec'ing a second bridge.
    : > "$TMP/a/calls"
    rc=0
    env HOME="$H" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/a/calls" "$CMD" > "$TMP/a/bare.out" 2>&1 || rc=$?
    [ "$rc" = 0 ] && pass "bare run: active service exits 0" || fail "bare run: active service exit $rc"
    expect_grep "bare run: says service is running" "tiiny-bridge-local is already running as a service on http://127.0.0.1:11435/" "$TMP/a/bare.out"
    expect_grep "bare run: hint web command" "tiiny-bridge-local web" "$TMP/a/bare.out"
    expect_grep "bare run: hint stop command" "tiiny-bridge-local stop" "$TMP/a/bare.out"
    expect_grep "bare run: checks /health" "tiiny-bridge-local --cli --url http://127.0.0.1:11435 health" "$TMP/a/calls"
    expect_count "bare run: bridge not started" "tiiny-bridge-local $" "$TMP/a/calls" 0
    # Bare start with no active service passes through to the bridge.
    : > "$TMP/a/calls"
    rc=0
    env HOME="$H" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/a/calls" STUB_ACTIVE=0 "$CMD" > "$TMP/a/bare-off.out" 2>&1 || rc=$?
    [ "$rc" = 0 ] && pass "bare run: inactive service exits 0" || fail "bare run: inactive service exit $rc"
    expect_count "bare run: starts bridge when service is inactive" "^tiiny-bridge-local $" "$TMP/a/calls" 1
    expect_no_grep "bare run: no hint when service is inactive" "already running" "$TMP/a/bare-off.out"
    # Export with flags always goes to the bridge, even with an active service.
    : > "$TMP/a/calls"
    env HOME="$H" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/a/calls" "$CMD" --mock-model > "$TMP/a/flags.out" 2>&1 || fail "flags run: exit $?"
    expect_grep "flags run: passes flags to the bridge" "tiiny-bridge-local --mock-model" "$TMP/a/calls"
    # Rerun keeps the edited settings and does not need the build to change them.
    echo "# edited" >> "$ENV"
    run_install a
    [ "$rc" = 0 ] && pass "rerun: exit 0" || fail "rerun: exit $rc"
    expect_grep "rerun: settings kept" "# edited" "$ENV"
    expect_grep "rerun: says settings kept" "Settings kept" "$TMP/a/out"
    expect_count "rerun: still one upstream line" "^TIINY_OPENAI_UPSTREAM=" "$ENV" 1
}

test_device_ip() {
    run_install dip --device-ip 192.0.2.10 --port 11499 --start
    [ "$rc" = 0 ] && pass "device-ip: exit 0" || { fail "device-ip: exit $rc"; cat "$TMP/dip/out" >&2; }
    expect_grep "device-ip: port used" "BRIDGE_LISTEN=127.0.0.1:11499" "$ENV"
    expect_grep "device-ip: sets TIINY_DEVICE_IP" "TIINY_DEVICE_IP=192.0.2.10" "$ENV"
    expect_grep "device-ip: upstream uses the device IP" "TIINY_OPENAI_UPSTREAM=http://192.0.2.10/v1" "$ENV"
    expect_count "device-ip: one upstream line" "^TIINY_OPENAI_UPSTREAM=" "$ENV" 1
    expect_grep "device-ip: service enabled and started" "systemctl --user enable --now tiiny-bridge-local.service" "$TMP/dip/calls"
    # Rerun with a new address updates the existing lines in place.
    run_install dip --device-ip 192.0.2.20
    [ "$rc" = 0 ] && pass "device-ip rerun: exit 0" || fail "device-ip rerun: exit $rc"
    expect_grep "device-ip rerun: new IP" "TIINY_DEVICE_IP=192.0.2.20" "$ENV"
    expect_grep "device-ip rerun: new upstream" "TIINY_OPENAI_UPSTREAM=http://192.0.2.20/v1" "$ENV"
    expect_count "device-ip rerun: still one upstream line" "^TIINY_OPENAI_UPSTREAM=" "$ENV" 1
    expect_count "device-ip rerun: still one device IP line" "^TIINY_DEVICE_IP=" "$ENV" 1
}

test_port_on_rerun() {
    run_install port --port 12000
    # Without --port a rerun keeps the port and must not report the default one.
    run_install port
    expect_grep "port rerun: port kept" "BRIDGE_LISTEN=127.0.0.1:12000" "$ENV"
    expect_grep "port rerun: summary shows the kept port" "WebUI: http://127.0.0.1:12000/" "$TMP/port/out"
    run_install port --port 13000
    [ "$rc" = 0 ] && pass "new port: exit 0" || fail "new port: exit $rc"
    expect_grep "new port: saved" "BRIDGE_LISTEN=127.0.0.1:13000" "$ENV"
    expect_count "new port: still one listen line" "^BRIDGE_LISTEN=" "$ENV" 1
    expect_grep "new port: summary" "WebUI: http://127.0.0.1:13000/" "$TMP/port/out"
    expect_grep "new port: running service needs a restart" "tiiny-bridge-local restart" "$TMP/port/out"
    # The address is where to open the WebUI, not the wildcard listen address.
    sed -i 's/^BRIDGE_LISTEN=.*/BRIDGE_LISTEN=0.0.0.0:13000/' "$ENV"
    run_install port
    expect_grep "wildcard listen: summary opens on this computer" "WebUI: http://127.0.0.1:13000/" "$TMP/port/out"
}

test_uninstall() {
    run_install u
    run_install u --uninstall
    [ "$rc" = 0 ] && pass "uninstall: exit 0" || fail "uninstall: exit $rc"
    [ ! -e "$CMD" ] && pass "uninstall: command removed" || fail "uninstall: command left"
    [ ! -e "$BIN" ] && pass "uninstall: binary removed" || fail "uninstall: binary left"
    [ ! -e "$UNIT" ] && pass "uninstall: unit removed" || fail "uninstall: unit left"
    [ -f "$ENV" ] && pass "uninstall: settings kept" || fail "uninstall: settings removed"
    expect_grep "uninstall: service disabled" "systemctl --user disable --now tiiny-bridge-local.service" "$TMP/u/calls"
    expect_grep "uninstall: says settings kept" "kept $ENV" "$TMP/u/out"
    run_install u --purge
    [ "$rc" != 0 ] && pass "purge needs --uninstall" || fail "purge alone exits 0"
    run_install u --uninstall --purge
    [ "$rc" = 0 ] && pass "uninstall --purge: exit 0" || fail "uninstall --purge: exit $rc"
    [ ! -e "$ENV" ] && pass "purge: settings removed" || fail "purge: settings left"
}

make_stubs
test_help
test_dry_run
test_install
test_device_ip
test_port_on_rerun
test_uninstall

if [ "$FAILS" -gt 0 ]; then
    echo "test-install-local: $FAILS failure(s)" >&2
    exit 1
fi
echo "test-install-local: all tests passed"
