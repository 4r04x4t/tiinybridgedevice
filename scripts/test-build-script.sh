#!/bin/sh
# Offline tests for go-bridge/build-openwrt-wr1043nd-v1.sh (POSIX shell).
# The build script runs with --dry-run, or against stub programs placed first
# on PATH (go, podman, docker, make, curl, upx), so nothing is downloaded,
# no container starts and no image is built. Everything is written to a
# temporary directory that is removed on exit.
set -eu
# Settings of the caller must not reach the build script under test.
unset GO_BUILD GO_IMAGE WORK_DIR FIRMWARE_PARTITION_SIZE UCI_HOSTNAME KEEP_WIFI USE_UPX

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="$ROOT/go-bridge/build-openwrt-wr1043nd-v1.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
trap 'exit 130' INT TERM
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
    write_stub go '[ "$1" = version ] && { echo "go version ${STUB_GO_VERSION:-go1.22.0-stub} linux/amd64"; exit 0; }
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
# status in $TMP/<name>/status. Every test calls the script through here, so
# an option the script does not know yet ends in a stubbed build, never in a
# real download or a write into the repository. Set T_GO_BUILD to pass
# GO_BUILD, T_IMAGE_SIZE for the size of the image the stub make leaves,
# T_PARTITION for FIRMWARE_PARTITION_SIZE and T_HOSTNAME for UCI_HOSTNAME.
run_build() {
    name="$1"
    shift
    dir="$TMP/$name"
    mkdir -p "$dir/work/openwrt-imagebuilder-22.03.5-ath79-generic.Linux-x86_64"
    : > "$dir/work/openwrt-imagebuilder-22.03.5-ath79-generic.Linux-x86_64/repositories.conf"
    : > "$dir/stub.log"
    rc=0
    env PATH="$TMP/stubs:$PATH" STUB_LOG="$dir/stub.log" WORK_DIR="$dir/work" OPENWRT_VER=22.03.5 \
        GO_BUILD="${T_GO_BUILD:-}" FAKE_IMAGE_SIZE="${T_IMAGE_SIZE:-7340861}" \
        ${T_PARTITION:+FIRMWARE_PARTITION_SIZE="$T_PARTITION"} ${T_HOSTNAME:+UCI_HOSTNAME="$T_HOSTNAME"} \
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

# first_boot_root <name>: a fake router root for running the first-boot
# script, with a uci stub that logs its calls and answers
# "get wireless.radio0.disabled" from $root/radio0-disabled.
first_boot_root() {
    root="$TMP/$1"
    mkdir -p "$root/bin" "$root/etc/init.d"
    : > "$root/etc/sysupgrade.conf"
    : > "$root/calls.log"
    cat > "$root/bin/uci" <<'EOF'
#!/bin/sh
echo "uci $*" >> "$FAKE_ROOT/calls.log"
if [ "$*" = "-q get wireless.radio0.disabled" ]; then
    [ -f "$FAKE_ROOT/radio0-disabled" ] && { cat "$FAKE_ROOT/radio0-disabled"; exit 0; }
    exit 1
fi
exit 0
EOF
    printf '#!/bin/sh\necho "wpad $*" >> "$FAKE_ROOT/calls.log"\n' > "$root/etc/init.d/wpad"
    chmod 0755 "$root/bin/uci" "$root/etc/init.d/wpad"
}

# run_first_boot <root>: runs the generated first-boot script with every
# /etc/ path moved under <root>.
run_first_boot() {
    sed "s|/etc/|$1/etc/|g" "$TMP/full/work/files/etc/uci-defaults/99-tiiny-bridge-hostname" > "$1/first-boot.sh"
    : > "$1/calls.log"
    env PATH="$1/bin:$PATH" FAKE_ROOT="$1" sh "$1/first-boot.sh" || fail "first-boot script exited $?"
}

# expect_kept_lines <description> <root>: each path is in sysupgrade.conf exactly once.
expect_kept_lines() {
    for p in /etc/init.d/tiiny-bridge /etc/wireguard /etc/tiiny-bridge; do
        n="$(grep -cxF "$2$p" "$2/etc/sysupgrade.conf" || true)"
        [ "$n" = 1 ] && pass "$1: $p kept once" || fail "$1: $p is in sysupgrade.conf $n times"
    done
}

test_first_boot_first_install() {
    root="$TMP/fb-new"
    first_boot_root fb-new
    run_first_boot "$root"
    expect_grep "first install disables radio0" "wireless.radio0.disabled=1" "$root/calls.log"
    expect_grep "first install turns off LAN DHCP" "dhcp.lan.ignore=1" "$root/calls.log"
    expect_grep "first install sets the hostname" "system.@system[0].hostname=tiiny-bridge" "$root/calls.log"
    expect_grep "first install disables wpad" "wpad disable" "$root/calls.log"
    expect_kept_lines "first install" "$root"
    [ -f "$root/etc/tiiny-bridge/first-install-done" ] && pass "first install writes the marker" \
        || fail "first install wrote no marker under /etc/tiiny-bridge"
}

test_first_boot_upgrade_keeps_settings() {
    root="$TMP/fb-new" # the router of the previous test, now upgraded with its settings kept
    run_first_boot "$root"
    expect_no_grep "upgrade leaves radio0 alone" "radio0.disabled=1" "$root/calls.log"
    expect_no_grep "upgrade leaves LAN DHCP alone" "dhcp.lan.ignore" "$root/calls.log"
    expect_no_grep "upgrade leaves the hostname alone" "hostname" "$root/calls.log"
    expect_no_grep "upgrade with Wi-Fi on leaves wpad enabled" "wpad disable" "$root/calls.log"
    expect_kept_lines "upgrade" "$root"
    echo 1 > "$root/radio0-disabled"
    run_first_boot "$root"
    expect_grep "upgrade with Wi-Fi off keeps wpad disabled" "wpad disable" "$root/calls.log"
}

test_first_boot_upgrade_from_older_build() {
    root="$TMP/fb-old" # an older build ran the bridge, but wrote no marker
    first_boot_root fb-old
    mkdir -p "$root/etc/tiiny-bridge/state"
    run_first_boot "$root"
    expect_no_grep "older build: radio0 left alone" "radio0.disabled=1" "$root/calls.log"
    expect_no_grep "older build: LAN DHCP left alone" "dhcp.lan.ignore" "$root/calls.log"
    expect_kept_lines "older build" "$root"
}

test_hostname_is_checked() {
    T_HOSTNAME="bad'name"
    run_build hostname --dry-run
    T_HOSTNAME=
    [ "$(status_of hostname)" != 0 ] && pass "a hostname with a quote is refused" || fail "a hostname with a quote was accepted"
}

test_go_build_uses_pinned_container_by_default() {
    run_build gocontainer
    log="$TMP/gocontainer/stub.log"
    [ "$(status_of gocontainer)" = 0 ] && pass "container build exits 0" || fail "container build exit status $(status_of gocontainer)"
    expect_grep "default build runs the pinned container image" "podman run" "$log"
    expect_grep "the container image is golang 1.22" "docker.io/library/golang:1.22-alpine" "$log"
    if grep -q "^go " "$log"; then fail "default build ran the host go"; else pass "default build ignores the host go"; fi
    expect_grep "the Go version is printed" "go version go0.0-stub-container" "$TMP/gocontainer/out"
    expect_grep "the container build turns off inlining in the main package" "go build -gcflags=-l " "$log"
    expect_no_grep "the container build keeps inlining in the standard library" "all=-l" "$log"
    [ -s "$TMP/gocontainer/work/files/usr/bin/tiiny-bridge" ] && pass "the container build writes into WORK_DIR" \
        || fail "the container build wrote no binary into WORK_DIR"
}

test_go_build_host_needs_opt_in() {
    T_GO_BUILD=host
    run_build gohost
    T_GO_BUILD=
    log="$TMP/gohost/stub.log"
    expect_grep "GO_BUILD=host uses the host go" "go build" "$log"
    expect_grep "GO_BUILD=host turns off inlining in the main package" "go build -gcflags=-l " "$log"
    expect_no_grep "GO_BUILD=host starts no container" "podman" "$log"
    expect_grep "GO_BUILD=host prints the Go version" "go version go1.22.0-stub linux/amd64" "$TMP/gohost/out"
    T_GO_BUILD=host; export STUB_GO_VERSION=go1.27.5
    run_build gonew
    T_GO_BUILD=; unset STUB_GO_VERSION
    expect_status "GO_BUILD=host refuses a newer Go" gonew nonzero
    expect_grep "the refusal names Go 1.22" "needs Go 1.22" "$TMP/gonew/out"
    expect_no_grep "nothing is built with a newer Go" "go build" "$TMP/gonew/stub.log"
    export MAX_BRIDGE_BYTES=11
    run_build toobig
    unset MAX_BRIDGE_BYTES
    expect_status "a binary over MAX_BRIDGE_BYTES is refused" toobig nonzero
    expect_grep "the refusal names the limit" "over MAX_BRIDGE_BYTES" "$TMP/toobig/out"
    T_GO_BUILD=bogus
    run_build gobogus
    T_GO_BUILD=
    [ "$(status_of gobogus)" != 0 ] && pass "an unknown GO_BUILD is refused" || fail "GO_BUILD=bogus was accepted"
    expect_grep "dry-run prints GO_BUILD" "[dry-run] GO_BUILD=container" "$TMP/dry/out"
    expect_grep "dry-run prints GO_IMAGE" "[dry-run] GO_IMAGE=docker.io/library/golang:1.22-alpine" "$TMP/dry/out"
}

# check_image <name> <image bytes> <partition bytes or "">: runs --check-image
# on a sparse fake image; results in $TMP/<name>/ as for run_build.
check_image() {
    dd if=/dev/zero of="$TMP/$1.bin" bs=1 count=0 seek="$2" 2>/dev/null
    T_PARTITION="$3"
    run_build "$1" --check-image "$TMP/$1.bin"
    T_PARTITION=
}

# expect_status <description> <name> <0|nonzero>
expect_status() {
    got="$(status_of "$2")"
    case "$3:$got" in
        0:0) pass "$1" ;;
        nonzero:0) fail "$1 (exit status 0)" ;;
        nonzero:*) pass "$1" ;;
        *) fail "$1 (exit status $got)"; cat "$TMP/$2/out" >&2 ;;
    esac
}

test_image_size_check() {
    check_image trial 7340861 ""
    expect_status "the trial build's image fits the default partition" trial 0
    expect_grep "the space left is rounded down to 64 KiB blocks" "786432 bytes (768 KiB)" "$TMP/trial/out"
    expect_no_grep "768 KiB left gives no warning" "Warning" "$TMP/trial/out"
    check_image tight 7800000 ""
    expect_status "an image that leaves 320 KiB still fits" tight 0
    expect_grep "less than 512 KiB left is warned about" "Warning" "$TMP/tight/out"
    check_image exact 8192000 ""
    expect_status "an image of exactly the partition size fits" exact 0
    expect_grep "a full partition leaves 0 bytes" "0 bytes (0 KiB)" "$TMP/exact/out"
    check_image over 8192001 ""
    expect_status "an image one byte too large is refused" over nonzero
    expect_grep "the refusal names the partition size" "8192000" "$TMP/over/out"
    check_image hex 7340861 0x7d0000
    expect_status "a hexadecimal partition size is accepted" hex 0
    check_image small 7340861 4194304
    expect_status "FIRMWARE_PARTITION_SIZE overrides the default" small nonzero
    check_image junk 7340861 8M
    expect_status "a partition size that is not a number is refused" junk nonzero
    T_IMAGE_SIZE=8300000
    run_build toolarge
    T_IMAGE_SIZE=
    [ "$(status_of toolarge)" != 0 ] && pass "a build whose image does not fit fails" || fail "a build with an oversized image succeeded"
    expect_grep "a build reports the space left" "space left for the overlay" "$TMP/full/out"
    run_build badarg --bogus
    expect_status "an unknown argument is refused, not ignored" badarg nonzero
    expect_grep "dry-run prints the partition size" "[dry-run] FIRMWARE_PARTITION_SIZE=8192000" "$TMP/dry/out"
}

test_work_dir_is_shown() {
    expect_grep "dry-run prints WORK_DIR" "[dry-run] WORK_DIR=$TMP/dry/work" "$TMP/dry/out"
    expect_grep "a build prints WORK_DIR" "==> Work directory: $TMP/full/work" "$TMP/full/out"
    run_build help --help
    expect_status "--help exits 0" help 0
    expect_grep "--help documents WORK_DIR" "WORK_DIR" "$TMP/help/out"
    expect_grep "--help names the default work directory" "go-bridge/openwrt-build" "$TMP/help/out"
    if [ -s "$TMP/help/stub.log" ]; then fail "--help ran a tool"; else pass "--help runs no tool"; fi
}

make_stubs
test_dry_run_shows_first_boot_script
run_build full
[ "$(status_of full)" = 0 ] && pass "stubbed build exits 0" || { fail "stubbed build exit status $(status_of full)"; cat "$TMP/full/out" >&2; }
test_first_boot_first_install
test_first_boot_upgrade_keeps_settings
test_first_boot_upgrade_from_older_build
test_hostname_is_checked
test_go_build_uses_pinned_container_by_default
test_go_build_host_needs_opt_in
test_image_size_check
test_work_dir_is_shown

if [ "$FAILS" -ne 0 ]; then
    echo "test-build-script: $FAILS check(s) failed" >&2
    exit 1
fi
echo "test-build-script: all checks passed"
