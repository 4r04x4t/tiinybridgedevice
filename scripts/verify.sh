#!/bin/sh
# Machine-checkable verification gate (Part P P-DEV, POSIX shell only).
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# syntax_check runs "bash -n" for bash scripts and "sh -n" for everything else,
# so a bash-only construct is not judged by a strict POSIX shell and vice versa.
syntax_check() {
    case "$(head -n 1 "$1")" in
        *bash*) bash -n "$1" ;;
        *) sh -n "$1" ;;
    esac
}

echo "=== 1. Interpreter policy check ==="
sh "$ROOT/scripts/check-no-python.sh"

echo "=== 2. Secret & exploit scan ==="
sh "$ROOT/scripts/preflight-secrets-selftest.sh"
sh "$ROOT/scripts/preflight-secrets.sh" --tree

echo "=== 3. Shell syntax checks ==="
for s in "$ROOT/scripts"/*.sh "$ROOT/scripts/claude-tiiny" "$ROOT/go-bridge"/*.sh \
    "$ROOT/test_bridge.sh" "$ROOT/go-bridge/tiiny-bridge.openwrt"; do
    [ -f "$s" ] || { echo "FAIL: expected shell script is missing: $s" >&2; exit 1; }
    syntax_check "$s"
done

echo "=== 3b. Firmware build script tests (offline, stubbed tools) ==="
sh "$ROOT/scripts/test-build-script.sh"

echo "=== 3c. PC install script tests (offline, stubbed tools) ==="
sh "$ROOT/scripts/test-install-pc.sh"
sh "$ROOT/scripts/test-install-local.sh"

# The router never runs commands for a client: the PC runner is left out
# of the MIPS build by build tags, and an unstripped MIPS build must not
# hold any of its symbols (the runnerServer methods and the runner
# functions, checked by name), and neither may the PC-only --cli client,
# the local-mode hook or the local PC tools (cli*.go, local_hook.go,
# local_pc_tools.go). The stripped size is printed for the flash
# budget; VERIFY_SIZE_BASELINE may name a file holding an earlier size in
# bytes, and then the delta against it is printed too.
ROUTER_BUILD_CHECK='CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -o /tmp/tb-syms . || exit 1
if go tool nm /tmp/tb-syms | grep -E "[[:space:]]main\.(\(\*runnerServer\)\.[A-Za-z]+|(prepareRunner|readRunnerConfig|runRunnerCommand|killProcessGroup|startInProcessGroup|ttyApprove|newRunnerServer|serveRunner|executePCRunnerCommand)\$)"; then
    echo "FAIL: the PC runner is linked into the router (MIPS) build" >&2; exit 1
fi
if go tool nm /tmp/tb-syms | grep -E "[[:space:]]main\.(runLocalHookCommand|postLocalSession|executeLocalPCTool|runCLIStats|cliExtMCPCommands|runCLIExtMCPAdd)\$"; then
    echo "FAIL: the PC-only CLI or local-mode hook is linked into the router (MIPS) build" >&2; exit 1
fi
if go tool nm /tmp/tb-syms | grep -E "net/http\.\(\*http2(Framer|serverConn|ClientConn)\)\.[A-Za-z]"; then
    echo "FAIL: the HTTP/2 stack is linked into the router (MIPS) build" >&2; exit 1
fi
size=$(wc -c < /tmp/tb); echo "mips binary size: $size bytes"
if [ "$size" -gt 10400000 ]; then echo "FAIL: the router (MIPS) binary is over 10400000 bytes" >&2; exit 1; fi
if [ -n "$TB_SIZE_BASELINE" ]; then echo "mips binary size delta: $((size - TB_SIZE_BASELINE)) bytes against $TB_SIZE_BASELINE"; fi'
TB_SIZE_BASELINE=""
if [ -n "${VERIFY_SIZE_BASELINE:-}" ] && [ -r "$VERIFY_SIZE_BASELINE" ]; then
    TB_SIZE_BASELINE="$(tr -dc '0-9' < "$VERIFY_SIZE_BASELINE")"
fi

echo "=== 4. Go fmt, vet, test, coverage, and MIPS build ==="
podman run --rm --no-hosts -v "$ROOT:/repo:Z" -w /repo/go-bridge -e ROUTER_BUILD_CHECK="$ROUTER_BUILD_CHECK" -e TB_SIZE_BASELINE="$TB_SIZE_BASELINE" docker.io/library/golang:1.22-alpine \
  sh -c 'unformatted="$(gofmt -l .)"; if [ -n "$unformatted" ]; then echo "FAIL: gofmt needed for:" >&2; echo "$unformatted" >&2; exit 1; fi; go vet ./... && go test -count=1 -cover ./... && CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o /tmp/tb . && ls -lh /tmp/tb && sh -c "$ROUTER_BUILD_CHECK"'


# The router is 32-bit MIPS, where int has 32 bits; on the amd64 host a
# narrowing int(...) conversion never truncates, so stage 4 cannot catch it.
# GOARCH=386 also has a 32-bit int and runs natively on amd64 without qemu.
echo "=== 4b. Go vet and test on 32-bit int (GOARCH=386) ==="
podman run --rm --no-hosts -v "$ROOT:/repo:Z" -w /repo/go-bridge -e GOARCH=386 docker.io/library/golang:1.22-alpine \
  sh -c 'go vet . && go test -count=1 .'

# Every release target must build: arm has a different syscall.Utsname type
# and a _mips.go file name silently excludes mipsle, which only shows here.
echo "=== 4c. Cross-build of the release targets (arm64, armv7, armv6, mipsle) ==="
podman run --rm --no-hosts -v "$ROOT:/repo:ro,Z" -w /repo/go-bridge -e CGO_ENABLED=0 -e GOOS=linux -e GOFLAGS=-buildvcs=false docker.io/library/golang:1.22-alpine \
  sh -c 'GOARCH=arm64 go build -o /dev/null . && GOARCH=arm GOARM=7 go build -o /dev/null . && GOARCH=arm GOARM=6 go build -o /dev/null . && GOARCH=mipsle GOMIPS=softfloat go build -o /dev/null .'

# Optional: the race detector needs cgo and a C compiler, and it is several
# times slower than the normal test run, so it only runs on demand:
#   VERIFY_RACE=1 sh scripts/verify.sh
if [ "${VERIFY_RACE:-0}" = "1" ]; then
    echo "=== 5. Go race detector (VERIFY_RACE=1) ==="
    podman run --rm --no-hosts -v "$ROOT:/repo:ro,Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
      sh -c 'apk add --no-cache gcc musl-dev >/dev/null && CGO_ENABLED=1 GOFLAGS=-buildvcs=false go test -race -count=1 ./...'
fi

echo "VERIFY OK"
