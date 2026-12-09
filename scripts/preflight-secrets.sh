#!/bin/sh
# POSIX shell secret & exploit-content scanner (K2, zero Python).
# Note: Operational Ollama startup/config commands in tiiny-discovery.md are intentionally allowed
# because they are required for arbitrary HuggingFace GGUF model downloads (no creds/RCE payload).
# Usage:
#   sh scripts/preflight-secrets.sh           # scans staged diff (for pre-commit hook)
#   sh scripts/preflight-secrets.sh --tree    # scans tracked working tree files
set -eu

MODE="${1:-staged}"
PATTERN='(BEGIN [A-Z ]*PRIVATE KEY|AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{20,}|xoxb-[A-Za-z0-9-]+|admin@localhost|diagnostic_probe)'

if [ "$MODE" = "--tree" ]; then
    HITS="$(git grep -nE "$PATTERN" -- ':!EXTENSION-PROPOSAL*.md' ':!scripts/preflight-secrets.sh' ':!CHANGELOG.md' 2>/dev/null || true)"
else
    HITS="$(git diff --cached -U0 -- ':!EXTENSION-PROPOSAL*.md' ':!scripts/preflight-secrets.sh' ':!CHANGELOG.md' | grep -E '^\+' | grep -E "$PATTERN" | grep -v 'preflight-allow' || true)"
fi

if [ -n "$HITS" ]; then
    echo "SECRET/EXPLOIT SCAN FAILED:" >&2
    echo "$HITS" >&2
    exit 1
fi
echo "Secret/exploit scan clean ($MODE)."

