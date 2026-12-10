#!/bin/sh
# digest.sh: short, bounded summaries of long outputs, so a coding agent reads less.
# POSIX shell only. Every section is capped at DIGEST_MAX lines (default 40),
# and every line is cut at 240 characters.
#   digest.sh gotest <log>            failures, panics, build errors, coverage, verdict
#   digest.sh diff [<rev-range>]      shortstat, commits in range, changed file names
#   digest.sh grep <pattern> [<path>] match counts per file, then the first matches
set -eu

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
MAX="${DIGEST_MAX:-40}"
case "$MAX" in '' | *[!0-9]*) MAX=40 ;; esac

usage() {
    sed -n '5,7p' "$0" | sed 's/^# //' >&2
    exit 2
}

need_repo() {
    git -C "$ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1 || {
        echo "digest: $ROOT is not a git work tree (call digest.sh by its real path)" >&2
        exit 2
    }
}

# cap prints at most MAX lines, each cut at 240 characters, and says how many it dropped.
cap() {
    cut -c1-240 | awk -v max="$MAX" '
        NR <= max { print }
        END { if (NR > max) printf "... (%d more lines not shown)\n", NR - max }'
}

section() { printf '## %s\n' "$1"; }

gotest() {
    log="$1"
    [ -f "$log" ] && [ -r "$log" ] || { echo "digest: cannot read file $log" >&2; exit 2; }
    # After a secret-scan failure the log holds the matched secret text: print nothing from it.
    if grep -q '^SECRET/EXPLOIT SCAN FAILED' "$log"; then
        echo "digest: secret-scan failure in $log; read it only with: sh .claude/skills/verify-gate/gate.sh --digest <log>" >&2
        exit 3
    fi
    printf 'log: %s (%s lines)\n' "$log" "$(wc -l < "$log" | tr -d ' ')"

    section "failing tests ($(grep -cE '^[[:space:]]*--- FAIL: ' "$log" || true))"
    # Every "--- FAIL:" line, plus the first 4 t.Errorf/t.Log lines ("    x_test.go:12: msg")
    # of each block. Without -v they follow the FAIL line; with -v they come before it.
    # Log lines of passing tests (-v) are dropped: they sit in buf until a PASS clears it.
    awk '
        /^[ \t]*--- FAIL: / { print; if (buf != "") printf "%s", buf; buf = ""; n = 0; after = 1; next }
        /^[ \t]*--- (PASS|SKIP): / || /^=== / { buf = ""; n = 0; after = 0; next }
        /^[ \t]+[A-Za-z0-9_.\/-]+\.go:[0-9]+: / {
            if (n >= 4) next
            n++
            if (after) print; else buf = buf $0 "\n"
        }' "$log" | cap

    section "panics"
    # The panic line plus the first 4 stack frames outside the Go runtime. Frames are the
    # tab-indented "<file>.go:N" lines; the scan ends at the next package, test or exit line.
    awk '
        /^panic: |^fatal error: / { print; n = 4; next }
        /^(ok|FAIL|PASS|---|===|exit=)/ { n = 0 }
        n > 0 && /^\t.*\.go:[0-9]+/ && !/\/usr\/local\/go\// { print; n--; next }' "$log" | cap

    section "build and vet errors"
    grep -E '^(\./|[A-Za-z0-9_./-]+/)?[A-Za-z0-9_-]+\.go:[0-9]+:[0-9]+: ' "$log" | cap || true

    section "package results"
    grep -E '^(ok|FAIL)[[:space:]]|^FAIL$|^\?[[:space:]]' "$log" | cap || true

    section "coverage"
    grep -oE 'coverage: [0-9.]+% of statements' "$log" | sort -u | cap || true

    section "gate verdict"
    grep -E '^=== [0-9]+[a-z]?\. |^VERIFY OK$|^FAIL: |^exit=[0-9]+$|FAILED|check clean|scan clean|self-test OK|all checks passed|check\(s\) failed' "$log" | cap || true
}

diff_digest() {
    need_repo
    if [ $# -eq 0 ]; then
        section "working tree vs HEAD"
        changed="$(git -C "$ROOT" diff HEAD --name-status)"
        untracked="$(git -C "$ROOT" ls-files --others --exclude-standard)"
        if [ -z "$changed" ] && [ -z "$untracked" ]; then
            echo "(no changes)"
            return
        fi
        git -C "$ROOT" diff HEAD --shortstat | cap
        [ -z "$changed" ] || printf '%s\n' "$changed" | cap
        section "untracked files"
        [ -z "$untracked" ] || printf '%s\n' "$untracked" | cap
        return
    fi
    section "range $1"
    git -C "$ROOT" diff --shortstat "$1" | cap
    case "$1" in
        *..*)
            section "commits"
            git -C "$ROOT" log --oneline "$1" | cap ;;
    esac
    section "changed files"
    git -C "$ROOT" diff --name-status "$1" | cap
}

# Searches tracked files only, so untracked scratch files (which may hold secrets) never print.
grep_digest() {
    need_repo
    pattern="$1"
    path="${2:-.}"
    [ -e "$ROOT/$path" ] || { echo "digest: no such path in the repo: $path" >&2; exit 2; }
    rc=0
    counts="$(git -C "$ROOT" grep -I -c -E -e "$pattern" -- "$path")" || rc=$?
    [ "$rc" -le 1 ] || { echo "digest: git grep failed (exit $rc)" >&2; exit 2; }
    [ -n "$counts" ] || { echo "no matches for: $pattern (in tracked files under $path)"; return; }
    section "matches per file (most first)"
    printf '%s\n' "$counts" | awk -F: '{ print $NF "\t" substr($0, 1, length($0) - length($NF) - 1) }' \
        | sort -k1,1nr | cap
    section "first matches"
    git -C "$ROOT" grep -I -n -E -e "$pattern" -- "$path" | cap || true
}

[ $# -ge 1 ] || usage
cmd="$1"
shift
case "$cmd" in
    gotest) [ $# -eq 1 ] || usage; gotest "$1" ;;
    diff) [ $# -le 1 ] || usage; diff_digest "$@" ;;
    grep) [ $# -ge 1 ] && [ $# -le 2 ] || usage; grep_digest "$@" ;;
    *) usage ;;
esac
