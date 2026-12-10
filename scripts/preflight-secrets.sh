#!/bin/sh
# POSIX shell secret & exploit-content scanner (K2, POSIX shell only).
# Note: Operational Ollama startup/config commands in tiiny-discovery.md are intentionally allowed
# because they are required for arbitrary HuggingFace GGUF model downloads (no creds/RCE payload).
# Usage (works from any directory; always scans the repository this script lives in):
#   sh scripts/preflight-secrets.sh           # scans the staged diff (for a pre-commit hook)
#   sh scripts/preflight-secrets.sh --tree    # scans every tracked file in the working tree
# A line that carries the marker "preflight-allow" is skipped in both modes; use it only for
# obviously fake fixtures that have to look like a credential.
# Self-test: sh scripts/preflight-secrets-selftest.sh
set -eu

MODE="${1:-staged}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# Credential shapes, one alternative per line (joined with "|" below). Scanned in EVERY file.
# B is a left boundary so that words such as "task-" or "shf_" do not start a match.
B='(^|[^A-Za-z0-9_-])'
V='[A-Za-z0-9._~!@#%^*+/=-]{8,}'
K='([Pp]assword|PASSWORD|[Pp]asswd|PASSWD|[Pp][Ss][Kk])'
CRED_PATTERN="$(paste -s -d '|' - <<PATTERNS
BEGIN [A-Z ]*PRIVATE KEY
AKIA[0-9A-Z]{16}
ghp_[A-Za-z0-9]{20,}
github_pat_[A-Za-z0-9_]{20,}
xoxb-[A-Za-z0-9-]+
(^|[^0-9])[0-9]{6,12}:[A-Za-z0-9_-]{35}
${B}hf_[A-Za-z0-9]{30,}
${B}sk-[A-Za-z0-9_-]{20,}
PrivateKey[[:space:]]*=[[:space:]]*[A-Za-z0-9+/]{43}=
${K}=["']?${V}
${K}[[:space:]]*:?=[[:space:]]*["']${V}
PATTERNS
)"

# Exploit-content literals. The bracketed letter keeps this file from matching itself.
# EXTENSION-PROPOSAL*.md is the rule text that names these literals as forbidden, so these
# two literals (and only these) are not searched there; credentials still are.
CONTENT_PATTERN='admin@local[h]ost|diagnostic_[p]robe'
CONTENT_EXCLUDE=':(top,exclude)EXTENSION-PROPOSAL*.md'

HITS=""

fail_git() {
    echo "SECRET/EXPLOIT SCAN FAILED: git $1 failed in $ROOT (exit $2); nothing was scanned." >&2
    exit 2
}

# git exits 0 on a match, 1 on no match and above 1 on a real error; a real error must
# never be reported as "clean".
scan_tree() {
    pattern="$1"
    shift
    rc=0
    out="$(git -C "$ROOT" grep -nIE -e "$pattern" -- "$@")" || rc=$?
    [ "$rc" -le 1 ] || fail_git grep "$rc"
    HITS="$HITS$out
"
}

scan_staged() {
    pattern="$1"
    shift
    rc=0
    diff="$(git -C "$ROOT" diff --cached -U0 --no-color -- "$@")" || rc=$?
    [ "$rc" -eq 0 ] || fail_git "diff --cached" "$rc"
    out="$(printf '%s\n' "$diff" | grep -E '^\+' | grep -E -e "$pattern" || true)"
    HITS="$HITS$out
"
}

case "$MODE" in
    --tree) SCAN=scan_tree ;;
    staged) SCAN=scan_staged ;;
    *) echo "usage: $0 [--tree]" >&2; exit 2 ;;
esac
"$SCAN" "$CRED_PATTERN" ':/'
"$SCAN" "$CONTENT_PATTERN" ':/' "$CONTENT_EXCLUDE"

HITS="$(printf '%s\n' "$HITS" | grep -v 'preflight-allow' | grep -v '^$' || true)"
if [ -n "$HITS" ]; then
    echo "SECRET/EXPLOIT SCAN FAILED:" >&2
    printf '%s\n' "$HITS" >&2
    exit 1
fi
echo "Secret/exploit scan clean ($MODE)."
