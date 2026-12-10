#!/bin/sh
# check-staged.sh MSGFILE [SCAN_LOG] - read-only checks before "git commit -F MSGFILE".
# Checks: repo identity, staged file names, files with both staged and unstaged
# changes, the commit message (Conventional Commits subject, no final period,
# blank second line, no trailer block as "git interpret-trailers --parse" sees it,
# no *-by:, Change-Id: or tool-attribution line anywhere), and the staged secret
# scan (scripts/preflight-secrets.sh, staged mode).
# Scan hits hold the matched text, so they go to SCAN_LOG (default MSGFILE.scan.log)
# and are never printed. Read them only with:
#   sh .claude/skills/verify-gate/gate.sh --digest SCAN_LOG
# Exit 0: all checks passed. Exit 1: a check failed. Exit 2: usage error.
# It does not run the gate: commit only after gate.sh printed "PASS (VERIFY OK, exit 0)".
set -eu

[ $# -ge 1 ] && [ $# -le 2 ] || { echo "usage: $0 MSGFILE [SCAN_LOG]" >&2; exit 2; }
MSG="$1"
SCAN="${2:-$1.scan.log}"
[ -s "$MSG" ] || { echo "check: message file missing or empty: $MSG" >&2; exit 2; }
# Relative paths would break after the cd below.
case "$MSG" in /*) ;; *) MSG="$PWD/$MSG" ;; esac
case "$SCAN" in /*) ;; *) SCAN="$PWD/$SCAN" ;; esac
ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"
bad=0
fail() { echo "FAIL: $*"; bad=1; }

# 1. Identity (AGENTS.md invariant 9). Report only; never change git config.
name="$(git config user.name || true)"
mail="$(git config user.email || true)"
[ "$name" = "4r04x4t" ] && [ "$mail" = "4r04x4t@users.noreply.github.com" ] \
    || fail "identity is '$name <$mail>'; stop and tell the owner (do not change git config)"

# 2. Staged names. 3. Same file also changed but not staged: the gate ran on the
#    working tree, so it did not test exactly what would be committed.
#    core.quotePath=false keeps unusual names unquoted, so the patterns match.
staged="$(git -c core.quotePath=false diff --cached --name-only)"
[ -n "$staged" ] || { echo "FAIL: nothing staged"; exit 1; }
unstaged="$(git -c core.quotePath=false diff --name-only)"
echo "staged:"
while IFS= read -r f; do
    echo "  $f"
    case "$f" in
        HANDOFF-PROMPT*.md) fail "$f: owner's untracked hand-off file, unstage it" ;;
        AGENTS.md|EXTENSION-PROPOSAL*.md|IMPLEMENTATION-PROMPT.md) fail "$f: owner-authored, must not change" ;;
        go-bridge/tiiny-bridge) fail "$f: compiled binary (AGENTS.md invariant 8)" ;;
        *.py|*.pyw|*.pyi|*.ipynb) fail "$f: interpreter policy (AGENTS.md invariant 11)" ;;
    esac
    if printf '%s\n' "$unstaged" | grep -Fxq -e "$f"; then
        fail "$f: has staged and unstaged changes; stage the whole file or stop and report"
    fi
done <<LIST
$staged
LIST

# 4. Message.
subject="$(sed -n 1p "$MSG")"
printf '%s\n' "$subject" | grep -qE '^(feat|fix|docs|test|refactor|ci|chore|style|perf)(\([a-z0-9._/-]+\))?!?: [^ ]' \
    || fail "subject is not 'type(scope): text': $subject"
case "$subject" in *.) fail "subject ends with a period" ;; esac
[ "${#subject}" -le 100 ] || fail "subject is ${#subject} characters; keep it at 100 or less"
[ -z "$(sed -n 2p "$MSG")" ] || fail "line 2 of the message must be blank"
# Owner's rule: no trailer and no attribution line of any kind.
[ -z "$(git interpret-trailers --parse < "$MSG")" ] \
    || fail "the last paragraph is a trailer block (git interpret-trailers --parse); reword or remove it"
trail="$(grep -inE '^[A-Za-z-]+-by:|^Change-Id:|generated with|noreply@anthropic\.com' "$MSG" | cut -d: -f1 | tr '\n' ' ' || true)"
[ -z "$trail" ] || fail "trailer or attribution text at message line $trail(owner's rule: none)"

# 5. Staged secret and exploit scan (AGENTS.md invariant 12).
rc=0
sh scripts/preflight-secrets.sh > "$SCAN" 2>&1 || rc=$?
if [ "$rc" -eq 0 ]; then
    echo "scan: staged diff clean"
else
    fail "staged scan exit $rc; read it only with: sh .claude/skills/verify-gate/gate.sh --digest $SCAN"
fi

if [ "$bad" -eq 0 ]; then echo "CHECK OK"; exit 0; fi
exit 1
