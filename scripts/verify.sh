#!/bin/sh
# Machine-checkable verification gate (Part P P-DEV, zero Python).
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

echo "=== 1. No-Python check ==="
if [ -n "$(git -C "$ROOT" ls-files '*.py')" ]; then
    echo "FAIL: tracked .py files found" >&2
    exit 1
fi
if grep -rIl 'python' "$ROOT/scripts" "$ROOT/go-bridge"/*.sh "$ROOT/.github" 2>/dev/null | grep -v 'verify\.sh'; then
    echo "FAIL: python reference found in scripts or GitHub automation" >&2
    exit 1
fi

echo "=== 2. Secret & exploit scan ==="
sh "$ROOT/scripts/preflight-secrets-selftest.sh"
sh "$ROOT/scripts/preflight-secrets.sh" --tree

echo "=== 3. Shell syntax checks ==="
for s in "$ROOT/scripts"/*.sh "$ROOT/go-bridge"/*.sh; do
    [ -f "$s" ] && sh -n "$s"
done

echo "=== 4. Go fmt, vet, test, coverage, and MIPS build ==="
podman run --rm --no-hosts -v "$ROOT:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'unformatted="$(gofmt -l .)"; if [ -n "$unformatted" ]; then echo "FAIL: gofmt needed for:" >&2; echo "$unformatted" >&2; exit 1; fi; go vet ./... && go test -count=1 -cover ./... && CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -ldflags="-s -w" -o /tmp/tb . && ls -lh /tmp/tb'

echo "VERIFY OK"
