#!/bin/sh
# Build the go-bridge test binary for the router (GOARCH=mips GOMIPS=softfloat,
# 32-bit big-endian) in a Debian Go 1.22 container and run it under qemu-mips
# with the runtime settings of go-bridge/tiiny-bridge.openwrt plus one CPU.
#
# Usage: qemu-test.sh [RUN_REGEX]   (no argument: every test)
# Env [default]:
#   ENGINE        podman or docker [first one found]
#   GO_IMAGE      [docker.io/library/golang:1.22-bookworm]
#   TEST_TIMEOUT  go test timeout inside the emulator [14m]
#   SKIP_REGEX    tests to skip [^TestResponsesViaChatUpstreamUnreachable$]
#                 (fails only under qemu-user: host errno 111); set it empty
#                 to run that test too
#
# Exit 0: every selected test passed. Lines starting with "qemu-test:" name
# the step that failed (apt-get, build, tests).
# The container needs network access once per run for apt-get (qemu-user).
# The repository is mounted read-only (some tests read ../README.md);
# nothing in it is written.
set -eu

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
GO_IMAGE="${GO_IMAGE:-docker.io/library/golang:1.22-bookworm}"
TEST_TIMEOUT="${TEST_TIMEOUT:-14m}"
SKIP_REGEX="${SKIP_REGEX-^TestResponsesViaChatUpstreamUnreachable\$}"
RUN_REGEX="${1:-.}"

if [ -z "${ENGINE:-}" ]; then
    for e in podman docker; do
        if command -v "$e" >/dev/null 2>&1; then ENGINE="$e"; break; fi
    done
fi
[ -n "${ENGINE:-}" ] || { echo "Error: neither podman nor docker found." >&2; exit 1; }
command -v "$ENGINE" >/dev/null 2>&1 || { echo "Error: $ENGINE not found." >&2; exit 1; }

set -- --rm -e RUN_REGEX="$RUN_REGEX" -e SKIP_REGEX="$SKIP_REGEX" \
    -e TEST_TIMEOUT="$TEST_TIMEOUT" -e DEBIAN_FRONTEND=noninteractive \
    -v "$ROOT:/repo:ro,Z" -w /repo/go-bridge
if [ "$ENGINE" = "podman" ]; then set -- "$@" --no-hosts; fi

"$ENGINE" run "$@" "$GO_IMAGE" sh -c '
set -eu
if ! { apt-get update -qq && apt-get install -y -qq --no-install-recommends qemu-user; } >/tmp/apt.log 2>&1; then
    tail -n 20 /tmp/apt.log >&2
    echo "qemu-test: apt-get failed" >&2
    exit 1
fi
if ! CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go test -c -o /tmp/bridge.test .; then
    echo "qemu-test: build failed" >&2
    exit 1
fi
ls -l /tmp/bridge.test
if GOMAXPROCS=1 GOMEMLIMIT=14MiB GOGC=400 qemu-mips /tmp/bridge.test \
    -test.count=1 -test.timeout="$TEST_TIMEOUT" -test.run "$RUN_REGEX" -test.skip "$SKIP_REGEX"; then
    echo "qemu-test: tests passed"
else
    echo "qemu-test: tests failed" >&2
    exit 1
fi
'
