#!/bin/sh
# No-Python gate (AGENTS.md section 4, invariant 11). POSIX shell only.
# Fails when any tracked file is a Python source, starts with a Python shebang, or names
# the interpreter (case-insensitive whole word "python", "python3", "python3.12", ...).
# Works from any directory; always checks the repository this script lives in.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORD='(^|[^A-Za-z0-9_])python[0-9.]*([^A-Za-z0-9_]|$)'

# Files that may use the word because they state or record the no-Python rule itself.
ALLOW_FILES='AGENTS.md
CHANGELOG.md
EXTENSION-PROPOSAL.md
EXTENSION-PROPOSAL-VISION.md
IMPLEMENTATION-PROMPT.md
docs/tasks/STATUS.md
skills/agile-clean-code/SKILL.md
scripts/check-no-python.sh'

# Single lines (ERE over "path:line:text") that use the word without running anything.
ALLOW_LINES='^go-bridge/main\.go:[0-9]+:.*"curl", "python", "mozilla"'

fail() {
    echo "FAIL: $1" >&2
    [ -z "${2:-}" ] || printf '%s\n' "$2" >&2
    exit 1
}

git_or_die() { # git_or_die <max-ok-status> <git args...>
    max="$1"
    shift
    rc=0
    OUT="$(git -C "$ROOT" "$@")" || rc=$?
    [ "$rc" -le "$max" ] || fail "git $1 failed in $ROOT (exit $rc); nothing was checked"
}

git_or_die 0 ls-files -- ':/*.py' ':/*.pyw' ':/*.pyi' ':/*.ipynb'
[ -z "$OUT" ] || fail "tracked Python files found:" "$OUT"

set -- grep -nIiE -e "$WORD" -- ':/'
OLDIFS="$IFS"
IFS='
'
for f in $ALLOW_FILES; do
    set -- "$@" ":(top,exclude,literal)$f"
done
IFS="$OLDIFS"
git_or_die 1 "$@"

# The name of this script contains the word; a reference to it is not an interpreter call.
HITS="$(printf '%s\n' "$OUT" | grep -vE -e "$ALLOW_LINES" \
    | sed 's/check-no-python\.sh/check-no-py.sh/g' | grep -iE -e "$WORD" || true)"
[ -z "$HITS" ] || fail "Python reference found (shebang or interpreter call):" "$HITS"

echo "No-Python check clean."
