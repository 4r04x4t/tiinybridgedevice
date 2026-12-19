#!/bin/sh
# Build the single-computer Linux binary tiiny-bridge-local from go-bridge/.
#
# Usage:
#   scripts/build-local.sh                  build for this computer's CPU
#   scripts/build-local.sh --arch amd64     build for one Linux CPU type
#   scripts/build-local.sh --arch all       build amd64 and arm64
#   scripts/build-local.sh --out DIR        output directory (default: dist)
#
# Uses the local go when it is at least the version in go-bridge/go.mod, else
# the pinned golang container with podman or docker.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist"
ARCH=""
GO_IMAGE="docker.io/library/golang:1.22-alpine"

usage() {
    sed -n '2,12s/^# \{0,1\}//p' "$0"
}

die() { echo "build-local: $*" >&2; exit 1; }
need_arg() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"; }

while [ $# -gt 0 ]; do
    case "$1" in
        --arch) need_arg "$@"; ARCH="$2"; shift ;;
        --out) need_arg "$@"; OUT="$2"; shift ;;
        -h | --help) usage; exit 0 ;;
        *) usage >&2; die "unknown option: $1" ;;
    esac
    shift
done

host_arch() {
    case "$(uname -m)" in
        x86_64 | amd64) echo amd64 ;;
        aarch64 | arm64) echo arm64 ;;
        armv7*) echo arm ;;
        i?86) echo 386 ;;
        *) die "unsupported CPU: $(uname -m)" ;;
    esac
}

go_mod_version() { sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$ROOT/go-bridge/go.mod" | head -n 1; }

version_ge() {
    have="$1" want="$2" i=1
    while [ "$i" -le 3 ]; do
        a="${have%%.*}"; b="${want%%.*}"
        [ -n "$a" ] || a=0
        [ -n "$b" ] || b=0
        [ "$a" -gt "$b" ] && return 0
        [ "$a" -lt "$b" ] && return 1
        case "$have" in *.*) have="${have#*.}" ;; *) have=0 ;; esac
        case "$want" in *.*) want="${want#*.}" ;; *) want=0 ;; esac
        i=$((i + 1))
    done
    return 0
}

local_go_ok() {
    command -v go > /dev/null 2>&1 || return 1
    have="$(go version 2>/dev/null | sed -n 's/.* go\([0-9][0-9.]*\).*/\1/p')"
    [ -n "$have" ] && version_ge "$have" "$(go_mod_version)"
}

container_tool() {
    if command -v podman > /dev/null 2>&1; then echo podman
    elif command -v docker > /dev/null 2>&1; then echo docker
    else return 1; fi
}

run_container() {
    tool="$1" arch="$2" out="$3"
    shift 3
    "$tool" run --rm --no-hosts -v "$ROOT:/repo:ro,Z" -v "$OUT:/out:Z" \
        -w /repo/go-bridge -e CGO_ENABLED=0 -e GOOS=linux -e GOARCH="$arch" "$@" \
        "$GO_IMAGE" go build -ldflags="-s -w" -o "/out/$(basename "$out")" .
}

build_one() {
    arch="$1" out="$2"
    mkdir -p "$(dirname "$out")"
    if local_go_ok; then
        echo "==> Building tiiny-bridge-local for linux/$arch with local go"
        if [ "$arch" = arm ]; then
            (cd "$ROOT/go-bridge" && env CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOARM=7 go build -ldflags="-s -w" -o "$out" .)
        else
            (cd "$ROOT/go-bridge" && env CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -ldflags="-s -w" -o "$out" .)
        fi
        return
    fi
    tool="$(container_tool)" || die "need go >= $(go_mod_version), podman or docker"
    echo "==> Building tiiny-bridge-local for linux/$arch in $GO_IMAGE with $tool"
    if [ "$arch" = arm ]; then
        run_container "$tool" "$arch" "$out" -e GOARM=7
    else
        run_container "$tool" "$arch" "$out"
    fi
}

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

case "$ARCH" in
    "")
        build_one "$(host_arch)" "$OUT/tiiny-bridge-local"
        echo "$OUT/tiiny-bridge-local"
        ;;
    all)
        for a in amd64 arm64; do build_one "$a" "$OUT/tiiny-bridge-local-linux-$a"; done
        ;;
    amd64 | arm64 | arm | 386)
        build_one "$ARCH" "$OUT/tiiny-bridge-local-linux-$ARCH"
        ;;
    *) die "unsupported --arch $ARCH (use amd64, arm64, arm, 386 or all)" ;;
esac
