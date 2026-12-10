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

echo "=== 4. Go fmt, vet, test, coverage, and MIPS build ==="
podman run --rm --no-hosts -v "$ROOT:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'unformatted="$(gofmt -l .)"; if [ -n "$unformatted" ]; then echo "FAIL: gofmt needed for:" >&2; echo "$unformatted" >&2; exit 1; fi; go vet ./... && go test -count=1 -cover ./... && CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o /tmp/tb . && ls -lh /tmp/tb'

echo "VERIFY OK"
