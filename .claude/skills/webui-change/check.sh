#!/bin/sh
# Focused WebUI checks: page size against the test cap, then the WebUI, i18n,
# locale, CSP and kiosk tests. Read-only; writes nothing into the repository.
set -eu

root=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$root/go-bridge"

[ -f webui.html ] || { echo 'FAIL: go-bridge/webui.html not found' >&2; exit 1; }
size=$(wc -c < webui.html | tr -d ' ')
cap=$(sed -n 's/^[[:space:]]*const before[[:space:]]*=[[:space:]]*\([0-9][0-9]*\).*/\1/p' \
	webui_round2_test.go 2>/dev/null | head -n 1)
if [ -z "$cap" ]; then
	echo "webui.html: $size bytes"
	echo 'WARN: size cap not found in webui_round2_test.go; the go test still checks it' >&2
else
	echo "webui.html: $size bytes, test cap: below $cap"
	if [ "$size" -ge "$cap" ]; then
		echo "FAIL: webui.html is not below the cap" >&2
		exit 1
	fi
fi

tests='WebUI|I18n|Locale|InlineScriptHashes|Kiosk'
status=0
if command -v go >/dev/null 2>&1; then
	out=$(go test -count=1 -run "$tests" . 2>&1) || status=$?
else
	# Same mount, workdir and --no-hosts as stage 4 of scripts/verify.sh.
	out=$(podman run --rm --no-hosts -v "$root:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
		go test -count=1 -run "$tests" . 2>&1) || status=$?
fi
# Every failing test name first, then the first error lines, then the tail.
printf '%s\n' "$out" | grep -E '^(--- FAIL|FAIL|ok|panic)' | head -n 40 || true
if [ "$status" -ne 0 ]; then
	printf '%s\n' "$out" | grep -E '_test\.go:[0-9]+:' | head -n 20 || true
	echo '--- last lines:'
	printf '%s\n' "$out" | tail -n 10
fi
exit "$status"
