#!/bin/sh
# Offline tests for scripts/install-pc.sh (POSIX shell).
# The installer runs with a temporary HOME and stub programs first on PATH
# (go, podman, docker, ssh, systemctl, claude), so nothing is built, no
# container starts, no router is contacted and the real home is untouched.
# The stub "go build" writes a stub tiiny-bridge that logs its arguments.
set -eu
unset XDG_CONFIG_HOME TIINY_BRIDGE_URL BRIDGE_AUTH_TOKEN

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
INSTALL="$ROOT/scripts/install-pc.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
trap 'exit 130' INT TERM
FAILS=0
# An obviously fake token; the router stub prints it.
FAKE_TOKEN="fake-$(echo tok)-for-tests-only"
export FAKE_TOKEN

fail() { echo "FAIL: $*" >&2; FAILS=$((FAILS + 1)); }
pass() { echo "ok: $*"; }

expect_grep() {
    if grep -qF -- "$2" "$3"; then pass "$1"; else fail "$1 (missing: $2)"; fi
}

expect_no_grep() {
    if grep -qF -- "$2" "$3"; then fail "$1 (unexpected: $2)"; else pass "$1"; fi
}

# expect_mode <description> <mode> <file>
expect_mode() {
    m="$(stat -c %a "$3" 2>/dev/null || echo missing)"
    if [ "$m" = "$2" ]; then pass "$1"; else fail "$1 (mode $m, want $2)"; fi
}

write_stub() {
    {
        printf '#!/bin/sh\n'
        printf 'echo "%s $*" >> "$STUB_LOG"\n' "$1"
        printf '%s\n' "$2"
    } > "$TMP/stubs/$1"
    chmod 0755 "$TMP/stubs/$1"
}

# The stub binary the stub build "produces".
BRIDGE_STUB='#!/bin/sh
echo "tiiny-bridge $*" >> "$STUB_LOG"
exit 0'

make_stubs() {
    mkdir -p "$TMP/stubs"
    printf '%s\n' "$BRIDGE_STUB" > "$TMP/bridge-stub"
    write_stub go '[ "$1" = version ] && { echo "go version go${STUB_GO_VERSION:-1.22.5} linux/amd64"; exit 0; }
out=""; prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out="$a"; prev="$a"; done
[ -n "$out" ] && cp "'"$TMP"'/bridge-stub" "$out"
exit 0'
    container='for a in "$@"; do
  case "$a" in *:/out|*:/out:*) dir="${a%%:/out*}"; cp "'"$TMP"'/bridge-stub" "$dir/tiiny-bridge" ;; esac
done
exit 0'
    write_stub podman "$container"
    write_stub docker "$container"
    write_stub ssh 'echo "$FAKE_TOKEN"'
    write_stub systemctl 'exit 0'
    write_stub claude 'exit 0'
}

# run_install <name> [args...]: runs the installer non-interactively with
# HOME=$TMP/<name>/home; output in $TMP/<name>/out, calls in $TMP/<name>/calls.
run_install() {
    name="$1"; shift
    mkdir -p "$TMP/$name/home"
    : > "$TMP/$name/calls"
    rc=0
    env HOME="$TMP/$name/home" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/$name/calls" \
        bash "$INSTALL" "$@" < /dev/null > "$TMP/$name/out" 2>&1 || rc=$?
    H="$TMP/$name/home"
    C="$H/.config/tiiny-bridge"
}

expect_token_hidden() {
    for f in "$TMP/$1/out" "$TMP/$1/calls"; do
        expect_no_grep "$1: token not printed ($(basename "$f"))" "$FAKE_TOKEN" "$f"
    done
}

test_help() {
    run_install help --help
    [ "$rc" = 0 ] && pass "help: exit 0" || fail "help: exit $rc"
    for o in --prefix --router --token-file --no-token --hook --no-hook --local-bridge --start --uninstall --purge --dry-run; do
        expect_grep "help: lists $o" "$o" "$TMP/help/out"
    done
    run_install bad --bogus
    [ "$rc" != 0 ] && pass "unknown option fails" || fail "unknown option exits 0"
}

test_dry_run() {
    run_install dry --dry-run --router root@192.0.2.1 --hook --local-bridge --start
    [ "$rc" = 0 ] && pass "dry-run: exit 0" || fail "dry-run: exit $rc"
    left="$(find "$H" -mindepth 1 | head -n 5)"
    [ -z "$left" ] && pass "dry-run: HOME unchanged" || fail "dry-run: created $left"
    for c in "go build" ssh systemctl tiiny-bridge podman; do
        expect_no_grep "dry-run: $c not run" "$c" "$TMP/dry/calls"
    done
    for s in "go build" "write $C/token" "mcp-sync --install-hook" "systemctl --user enable --now" "Dry run"; do
        expect_grep "dry-run: prints $s" "$s" "$TMP/dry/out"
    done
}

test_install() {
    run_install a --router root@192.0.2.1
    [ "$rc" = 0 ] && pass "install: exit 0" || { fail "install: exit $rc"; cat "$TMP/a/out" >&2; }
    expect_mode "install: binary 0755" 755 "$H/.local/bin/tiiny-bridge"
    expect_mode "install: token 0600" 600 "$C/token"
    expect_mode "install: config dir 0700" 700 "$C"
    [ "$(cat "$C/token")" = "$FAKE_TOKEN" ] && pass "install: token copied" || fail "install: wrong token"
    [ "$(tail -c 1 "$C/token" | od -An -c | tr -d ' ')" != '\n' ] && pass "install: no trailing newline" || fail "install: trailing newline"
    expect_grep "install: ssh to the router" "ssh root@192.0.2.1 . /etc/tiiny-bridge/secrets.env" "$TMP/a/calls"
    expect_grep "install: mcp-sync ran" "tiiny-bridge --cli mcp-sync" "$TMP/a/calls"
    expect_no_grep "install: no hook by default" "--install-hook" "$TMP/a/calls"
    expect_grep "install: PATH warning" "is not on PATH" "$TMP/a/out"
    expect_grep "install: next command" "tiiny-bridge --cli --url http://192.0.2.1:11435 health" "$TMP/a/out"
    left="$(find "$H/.local/bin" -name '.tiiny-bridge-build*')"
    [ -z "$left" ] && pass "install: build dir removed" || fail "install: left $left"
    expect_token_hidden a
    # Second run: keeps the token, no ssh.
    : > "$TMP/a/calls"
    env HOME="$H" PATH="$TMP/stubs:/usr/bin:/bin" STUB_LOG="$TMP/a/calls" \
        bash "$INSTALL" --router root@192.0.2.1 --hook < /dev/null > "$TMP/a/out" 2>&1 || fail "rerun: exit $?"
    expect_no_grep "rerun: no ssh" "ssh " "$TMP/a/calls"
    expect_grep "rerun: token kept" "(kept)" "$TMP/a/out"
    expect_grep "rerun: --hook installs the hook" "mcp-sync --install-hook" "$TMP/a/calls"
    expect_mode "rerun: token still 0600" 600 "$C/token"
    expect_token_hidden a
}

test_token_file_and_no_token() {
    mkdir -p "$TMP/tf"
    printf '%s\n' "$FAKE_TOKEN" > "$TMP/tf/src"
    run_install tf --token-file "$TMP/tf/src" --no-mcp
    [ "$(cat "$C/token")" = "$FAKE_TOKEN" ] && pass "token-file: copied without newline" || fail "token-file: wrong content"
    expect_mode "token-file: 0600" 600 "$C/token"
    expect_no_grep "token-file: no mcp-sync with --no-mcp" "mcp-sync" "$TMP/tf/calls"
    expect_token_hidden tf
    run_install nt --no-token
    [ ! -e "$C/token" ] && pass "no-token: no token file" || fail "no-token: token written"
    expect_no_grep "no-token: no ssh" "ssh " "$TMP/nt/calls"
    run_install quiet
    [ ! -e "$C/token" ] && pass "non-interactive without --router: no ssh copy" || fail "token copied without asking"
}

test_container_build() {
    STUB_GO_VERSION=1.21.0; export STUB_GO_VERSION
    run_install old --no-token --no-mcp
    unset STUB_GO_VERSION
    expect_grep "old go: podman build" "podman run --rm --no-hosts" "$TMP/old/calls"
    expect_grep "old go: pinned image" "golang:1.22-alpine" "$TMP/old/calls"
    expect_mode "old go: binary 0755" 755 "$H/.local/bin/tiiny-bridge"
}

test_local_bridge() {
    run_install b --no-token --no-mcp --local-bridge --start --prefix "$TMP/b/home/bin"
    [ "$rc" = 0 ] && pass "local-bridge: exit 0" || { fail "local-bridge: exit $rc"; cat "$TMP/b/out" >&2; }
    unit="$H/.config/systemd/user/tiiny-bridge.service"
    expect_mode "local-bridge: env 0600" 600 "$C/env"
    expect_grep "local-bridge: listen loopback" "BRIDGE_LISTEN=127.0.0.1:11435" "$C/env"
    expect_grep "local-bridge: upstream like the system unit" "TIINY_OPENAI_UPSTREAM=http://openai.api.tiiny/v1" "$C/env"
    expect_no_grep "local-bridge: no token set in env" "BRIDGE_AUTH_TOKEN=x" "$C/env"
    expect_grep "local-bridge: unit ExecStart" "ExecStart=$TMP/b/home/bin/tiiny-bridge" "$unit"
    expect_grep "local-bridge: unit env file" "EnvironmentFile=-%h/.config/tiiny-bridge/env" "$unit"
    expect_grep "local-bridge: enabled" "systemctl --user enable --now tiiny-bridge.service" "$TMP/b/calls"
    expect_grep "local-bridge: next command" "tiiny-bridge --cli health" "$TMP/b/out"
    echo "# edited" >> "$C/env"
    run_install b --no-token --no-mcp --local-bridge --prefix "$TMP/b/home/bin"
    expect_grep "local-bridge rerun: env kept" "# edited" "$C/env"
    expect_no_grep "local-bridge rerun: no start without --start" "enable --now" "$TMP/b/calls"
}

test_uninstall() {
    run_install u --router root@192.0.2.1 --local-bridge
    run_install u --uninstall
    [ ! -e "$H/.local/bin/tiiny-bridge" ] && pass "uninstall: binary removed" || fail "uninstall: binary left"
    [ ! -e "$H/.config/systemd/user/tiiny-bridge.service" ] && pass "uninstall: unit removed" || fail "uninstall: unit left"
    expect_grep "uninstall: hook removed" "mcp-sync --uninstall-hook" "$TMP/u/calls"
    expect_grep "uninstall: unit disabled" "systemctl --user disable --now" "$TMP/u/calls"
    [ -f "$C/token" ] && pass "uninstall: token kept" || fail "uninstall: token removed"
    run_install u --uninstall --purge
    [ ! -e "$C/token" ] && [ ! -e "$C/env" ] && pass "purge: token and env removed" || fail "purge: files left"
    expect_token_hidden u
}

make_stubs
test_help
test_dry_run
test_install
test_token_file_and_no_token
test_container_build
test_local_bridge
test_uninstall

if [ "$FAILS" -gt 0 ]; then
    echo "test-install-pc: $FAILS failure(s)" >&2
    exit 1
fi
echo "test-install-pc: all tests passed"
