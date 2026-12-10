#!/bin/sh
# Self-test for scripts/preflight-secrets.sh (shell tools only).
# Builds a throwaway git repository, feeds it one fake credential per pattern and checks that
# the scanner fails for each (staged and --tree mode) and passes for clean content.
# Every sample is assembled at run time from harmless pieces, so this file stays clean itself.
set -eu

SRC="$(cd "$(dirname "$0")" && pwd)/preflight-secrets.sh"
command -v git >/dev/null 2>&1 || { echo "SELFTEST FAILED: git is required" >&2; exit 1; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT INT TERM
REPO="$WORK/repo"
SCAN="$REPO/scripts/preflight-secrets.sh"
FAILS=0

# Keep git from walking up into a surrounding repository or reading the user's config.
GIT_CEILING_DIRECTORIES="$WORK"
GIT_CONFIG_GLOBAL=/dev/null
GIT_CONFIG_NOSYSTEM=1
export GIT_CEILING_DIRECTORIES GIT_CONFIG_GLOBAL GIT_CONFIG_NOSYSTEM

g() { git -C "$REPO" -c user.name=selftest -c user.email=selftest@example.invalid -c commit.gpgsign=false "$@"; }

rep() { # rep <char> <count>
    printf "%${2}s" '' | tr ' ' "$1"
}

expect() { # expect <fail|pass> <mode-arg-or-empty> <label>
    rc=0
    (cd / && sh "$SCAN" ${2:+"$2"}) >"$WORK/out" 2>&1 || rc=$?
    case "$1:$rc" in
        fail:1|pass:0) return 0 ;;
    esac
    echo "SELFTEST FAILED: $3 (${2:-staged}): want $1, scanner exit $rc" >&2
    sed 's/^/    /' "$WORK/out" >&2
    FAILS=$((FAILS + 1))
}

check_sample() { # check_sample <label> <line>
    printf '%s\n' "$2" > "$REPO/sample.txt"
    g add sample.txt
    expect fail "" "$1"
    g commit -q -m "sample $1"
    expect fail --tree "$1"
    printf '%s # preflight-allow\n' "$2" > "$REPO/sample.txt"
    g add sample.txt
    expect pass "" "$1 with allow marker"
    g commit -q -m "allowed $1"
    expect pass --tree "$1 with allow marker"
}

mkdir -p "$REPO/scripts" "$REPO/sub"
git init -q "$REPO"
cp "$SRC" "$SCAN"

echo "nothing to see here: pass""word=\$FROM_ENV, token=<placeholder>" > "$REPO/clean.txt"
g add clean.txt
expect pass "" "clean file"
g commit -q -m "clean"
expect pass --tree "clean file"

A35="$(rep a 35)"
check_sample "PEM private key"    "-----BEGIN RSA PRIV""ATE KEY-----"
check_sample "AWS access key id"  "AK""IA$(rep Q 16)"
check_sample "GitHub token"       "gh""p_$(rep b 36)"
check_sample "GitHub fine-grained" "github""_pat_$(rep c 30)"
check_sample "Slack bot token"    "xo""xb-$(rep 1 12)-abcdef"
check_sample "Telegram bot token" "bot=$(rep 7 9):$A35"
check_sample "HuggingFace token"  "h""f_$(rep d 34)"
check_sample "OpenAI key"         "s""k-$(rep e 40)"
check_sample "Anthropic key"      "s""k-ant-api03-$(rep f 40)"
check_sample "WireGuard key"      "Private""Key = $(rep g 43)="
check_sample "password literal"   "pass""word=$(rep h 12)"
check_sample "quoted password"    "Pass""word := \"$(rep h 12)\""
check_sample "passwd literal"     "pass""wd='$(rep i 12)'"
check_sample "psk literal"        "WIFI_P""SK=$(rep j 12)"
check_sample "default login"      "admin@local""host"
check_sample "probe payload"      "diagnostic_""probe"

# The scan must cover the whole repository, also for files in a subdirectory.
printf '%s\n' "h""f_$(rep k 34)" > "$REPO/sub/deep.txt"
g add sub/deep.txt
g commit -q -m "deep sample"
expect fail --tree "file in a subdirectory"
g rm -q sub/deep.txt
g commit -q -m "remove deep sample"
expect pass --tree "after removing the sample"

# A git failure (here: not a repository) must fail the scan instead of reporting "clean".
mkdir -p "$WORK/norepo/scripts"
cp "$SRC" "$WORK/norepo/scripts/preflight-secrets.sh"
for mode in "" --tree; do
    rc=0
    sh "$WORK/norepo/scripts/preflight-secrets.sh" ${mode:+"$mode"} >"$WORK/out" 2>&1 || rc=$?
    if [ "$rc" -le 1 ] || grep -q 'scan clean' "$WORK/out"; then
        echo "SELFTEST FAILED: git failure (${mode:-staged}) was not reported, scanner exit $rc" >&2
        FAILS=$((FAILS + 1))
    fi
done

if [ "$FAILS" -ne 0 ]; then
    echo "SECRET SCAN SELFTEST FAILED ($FAILS check(s))" >&2
    exit 1
fi
echo "Secret scan self-test OK."
