#!/bin/sh
# Offline tests for go-bridge/build-openwrt-wr1043nd-v1.sh (POSIX shell).
# The build script runs with --dry-run, or against stub programs placed first
# on PATH (go, podman, docker, make, curl, upx), so nothing is downloaded,
# no container starts and no image is built. Everything is written to a
# temporary directory that is removed on exit.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="$ROOT/go-bridge/build-openwrt-wr1043nd-v1.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM
FAILS=0

fail() { echo "FAIL: $*" >&2; FAILS=$((FAILS + 1)); }
pass() { echo "ok: $*"; }

# expect_grep <description> <fixed string> <file>
expect_grep() {
    if grep -qF -- "$2" "$3"; then pass "$1"; else fail "$1 (missing: $2)"; fi
}

# expect_no_grep <description> <fixed string> <file>
expect_no_grep() {
    if grep -qF -- "$2" "$3"; then fail "$1 (unexpected: $2)"; else pass "$1"; fi
}

# write_stub <name> <body>: an executable stub that logs its arguments.
write_stub() {
    {
        printf '#!/bin/sh\n'
        printf 'echo "%s $*" >> "$STUB_LOG"\n' "$1"
        printf '%s\n' "$2"
    } > "$TMP/stubs/$1"
    chmod 0755 "$TMP/stubs/$1"
}

make_stubs() {
    mkdir -p "$TMP/stubs"
    # go: "go version" prints a version, "go build ... -o FILE" writes FILE.
    write_stub go '[ "$1" = version ] && { echo "go version go0.0-stub linux/amd64"; exit 0; }
out=""; prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out="$a"; prev="$a"; done
[ -n "$out" ] && echo stub-binary > "$out"
exit 0'
    # podman/docker: the build writes tiiny-bridge into the directory mounted at /out.
    container_body='echo "go version go0.0-stub-container linux/amd64"
for a in "$@"; do
  case "$a" in *:/out|*:/out:*) dir="${a%%:/out*}"; echo stub-binary > "$dir/tiiny-bridge" ;; esac
done
exit 0'
    write_stub podman "$container_body"
    write_stub docker "$container_body"
    # make: "make -C DIR image ..." leaves a sysupgrade image of FAKE_IMAGE_SIZE bytes.
    write_stub make 'dir=""; prev=""
for a in "$@"; do [ "$prev" = "-C" ] && dir="$a"; prev="$a"; done
out="$dir/bin/targets/ath79/generic"
mkdir -p "$out"
dd if=/dev/zero of="$out/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin" \
  bs=1 count=0 seek="${FAKE_IMAGE_SIZE:-7340861}" 2>/dev/null
exit 0'
    write_stub curl 'echo "stub curl must not be called" >&2; exit 1'
    write_stub upx 'exit 0'
}

# run_build <name> [script args...]: runs the build script with the stubs in a
# fresh work directory $TMP/<name>/work; output in $TMP/<name>/out, exit
# status in $TMP/<name>/status.
run_build() {
    name="$1"
    shift
    dir="$TMP/$name"
    mkdir -p "$dir/work/openwrt-imagebuilder-22.03.5-ath79-generic.Linux-x86_64"
    : > "$dir/work/openwrt-imagebuilder-22.03.5-ath79-generic.Linux-x86_64/repositories.conf"
    : > "$dir/stub.log"
    rc=0
    env PATH="$TMP/stubs:$PATH" STUB_LOG="$dir/stub.log" WORK_DIR="$dir/work" OPENWRT_VER=22.03.5 \
        bash "$BUILD" "$@" > "$dir/out" 2>&1 || rc=$?
    echo "$rc" > "$dir/status"
}

status_of() { cat "$TMP/$1/status"; }

test_dry_run_shows_first_boot_script() {
    run_build dry --dry-run
    out="$TMP/dry/out"
    [ "$(status_of dry)" = 0 ] && pass "dry-run exits 0" || fail "dry-run exit status $(status_of dry)"
    expect_grep "dry-run names the first-boot script" "/etc/uci-defaults/99-tiiny-bridge-hostname" "$out"
    expect_grep "dry-run shows the sysupgrade.conf lines" "/etc/sysupgrade.conf" "$out"
    if [ -s "$TMP/dry/stub.log" ]; then fail "dry-run ran a tool: $(cat "$TMP/dry/stub.log")"; else pass "dry-run runs no tool"; fi
    if [ -e "$TMP/dry/work/files" ]; then fail "dry-run wrote into WORK_DIR"; else pass "dry-run writes nothing"; fi
}

make_stubs
test_dry_run_shows_first_boot_script

if [ "$FAILS" -ne 0 ]; then
    echo "test-build-script: $FAILS check(s) failed" >&2
    exit 1
fi
echo "test-build-script: all checks passed"
