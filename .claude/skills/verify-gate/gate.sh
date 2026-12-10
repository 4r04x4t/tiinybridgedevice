#!/bin/sh
# Run the repository verification gate (scripts/verify.sh) with the output kept
# out of the terminal, then print PASS or FAIL, the log path and, on failure, a
# short digest of the log. POSIX shell only.
#
# Usage:
#   sh .claude/skills/verify-gate/gate.sh [LOG]        run the gate, log to LOG (default: a mktemp file)
#   sh .claude/skills/verify-gate/gate.sh --digest LOG print the digest of an existing log, run nothing
#
# VERIFY_RACE=1 is passed through to scripts/verify.sh (optional race stage).
# Exit status: the gate's status; 1 when the gate exited 0 without "VERIFY OK";
# 2 when the log cannot be written or read (the gate did not run).
set -eu

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
CAP=20      # lines per digest section
WIDTH=300   # characters per printed line
TOTAL=80    # lines for the whole digest

# section <title> <lines>: print a titled block only when it has content, at
# most CAP lines, and say how many were left out.
section() {
    [ -n "$2" ] || return 0
    printf '%s\n' "-- $1"
    printf '%s\n' "$2" | head -n "$CAP"
    n="$(printf '%s\n' "$2" | wc -l)"
    if [ "$n" -gt "$CAP" ]; then
        printf '%s\n' "... ($((n - CAP)) more, see log)"
    fi
}

# block_after <marker ERE> <keep ERE> <log>: lines right after the marker that
# match <keep>, until the first line that does not.
block_after() {
    awk -v m="$1" -v k="$2" '
        on && $0 ~ k { print; next }
        { on = 0 }
        $0 ~ m { on = 1 }
    ' "$3"
}

# last_line <log>: last non-blank line, ignoring a trailing "exit=N" that other
# run patterns append.
last_line() {
    grep -v '^[[:space:]]*$' "$1" | grep -vE '^exit=[0-9]+$' | tail -n 1 || true
}

digest() {
    log="$1"
    if [ "$(last_line "$log")" = "VERIFY OK" ]; then
        echo "-- log ends with VERIFY OK (still check the exit status)"
    else
        echo "-- log does not end with VERIFY OK"
    fi
    section "last stage started (on a failed run: the failing stage)" \
        "$(grep -E '^=== ' "$log" | tail -n 1 || true)"

    # The scanner prints its hits with the matched text. When it failed, show
    # only path:line (tree mode) or a placeholder (staged mode, "+text" lines)
    # and nothing else from the log, so a real secret never reaches the reader.
    if grep -qE '^SECRET/EXPLOIT SCAN FAILED:[[:space:]]*$' "$log"; then
        section "secret/exploit scan hits (text hidden)" \
            "$(block_after '^SECRET/EXPLOIT SCAN FAILED:[[:space:]]*$' '^([^:[:space:]]+:[0-9]+:|[+])' "$log" \
                | sed -E -e 's/^[+].*/(staged diff line, text hidden; locate it with git diff --cached -U0)/' \
                         -e 's/^([^:[:space:]]+:[0-9]+):.*/\1/')"
        echo "-- rest of the log hidden: it holds the hit text; do not tail, grep or cat it"
        return 0
    fi

    section "gofmt needed for" \
        "$(block_after 'FAIL: gofmt needed for' '[.]go$' "$log")"
    section "vet / compile lines" \
        "$(grep -E '^(vet: |# |(\./)?[A-Za-z0-9_./-]+\.go:[0-9]+:[0-9]+: )' "$log" || true)"
    section "failed tests" \
        "$(grep -E '^[[:space:]]*--- FAIL|^FAIL[[:space:]]' "$log" || true)"
    section "test messages" \
        "$(grep -E '^[[:space:]]+[A-Za-z0-9_]+_test\.go:[0-9]+: ' "$log" || true)"
    section "panics" \
        "$(grep -E -A 4 '^(panic: |fatal error: )' "$log" || true)"
    section "network guard: non-loopback targets" \
        "$(block_after 'tried to reach non-loopback targets' '^[[:space:]]+' "$log")"
    section "network guard: blocked attempts" \
        "$(grep -E 'network guard: blocked' "$log" || true)"
    # The interpreter policy check prints its hits after one of these headers.
    section "interpreter policy hits (path:line)" \
        "$(block_after '^FAIL: tracked .* files found:|reference found [(]' '.' "$log" \
            | grep -v '^=== ' | cut -d: -f1,2)"
    section "scan self-test / other FAIL lines" \
        "$(grep -E '^(FAIL: |SELFTEST FAILED|SECRET SCAN SELFTEST FAILED|SECRET/EXPLOIT SCAN FAILED: git|test-build-script: .*failed)' "$log" | grep -vE 'gofmt needed for|non-loopback targets' || true)"
    section "shell syntax errors" \
        "$(grep -iE 'syntax error|unexpected' "$log" | grep -vE '^[[:space:]]' || true)"
    section "log tail" "$(tail -n 5 "$log")"
}

# bounded_digest <log>: the digest, cut in lines and in width.
bounded_digest() {
    digest "$1" | head -n "$TOTAL" | cut -c "1-$WIDTH"
}

if [ "${1:-}" = "--digest" ]; then
    [ $# -eq 2 ] || { echo "usage: $0 --digest LOG" >&2; exit 2; }
    { [ -f "$2" ] && [ -r "$2" ]; } || { echo "gate: cannot read log: $2" >&2; exit 2; }
    bounded_digest "$2"
    exit 0
fi

[ -f "$ROOT/scripts/verify.sh" ] || { echo "gate: scripts/verify.sh not found under $ROOT" >&2; exit 2; }
LOG="${1:-$(mktemp "${TMPDIR:-/tmp}/verify-gate.XXXXXX")}"
{ true > "$LOG"; } 2>/dev/null || { echo "gate: cannot write log: $LOG (gate not run)" >&2; exit 2; }
VERIFY_RACE="${VERIFY_RACE:-0}"
export VERIFY_RACE

rc=0
sh "$ROOT/scripts/verify.sh" >"$LOG" 2>&1 || rc=$?
if [ "$rc" -eq 0 ] && [ "$(last_line "$LOG")" != "VERIFY OK" ]; then
    rc=1
fi

if [ "$rc" -eq 0 ]; then
    echo "PASS (VERIFY OK, exit 0)"
    echo "log: $LOG"
    exit 0
fi
echo "FAIL (exit $rc)"
echo "log: $LOG"
bounded_digest "$LOG"
exit "$rc"
