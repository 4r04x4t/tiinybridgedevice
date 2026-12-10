#!/bin/sh
# Show where one bridge setting appears in each layer, and which layers miss it.
# Usage: sh .claude/skills/add-setting/trace.sh ENV_KEY [flag-name] [json_field]
# Example: sh .claude/skills/add-setting/trace.sh TELEGRAM_ADMIN_USERS tg-admin-users admin_users
# Read-only. It searches tracked and untracked files in the working tree.
set -eu

KEY=${1:?usage: trace.sh ENV_KEY [flag-name] [json_field]}
FLAG=${2:-}
FIELD=${3:-}
FLAG=${FLAG#--}
case "$KEY" in *[!A-Z0-9_]*) echo "ENV_KEY must be A-Z, 0-9 and _ only" >&2; exit 2 ;; esac
case "$FLAG" in -*|*[!a-z0-9-]*) echo "flag-name must be a-z, 0-9 and - only, without leading dashes" >&2; exit 2 ;; esac
case "$FIELD" in *[!a-z0-9_]*) echo "json_field must be a-z, 0-9 and _ only" >&2; exit 2 ;; esac

cd "$(git rev-parse --show-toplevel)"

# report LABEL HITS: print ok and up to 3 hits, or MISS.
report() {
    hits=$(printf '%s\n' "$2" | sed '/^$/d' | cut -c1-150 | head -n 3)
    if [ -n "$hits" ]; then
        printf 'ok    %s\n' "$1"
        printf '%s\n' "$hits" | sed 's/^/        /'
    else
        printf 'MISS  %s\n' "$1"
    fi
}

# show LABEL MODE PATTERN PATHSPEC...  (MODE is -F for a fixed string or -E for a regex)
show() {
    label=$1 mode=$2 pattern=$3
    shift 3
    report "$label" "$(git grep --untracked -n "$mode" -e "$pattern" -- "$@" 2>/dev/null || true)"
}

S=go-bridge/tiiny-bridge.openwrt
R=go-bridge/router_admin.go
show "env read in Go (flag default in main.go, or os.Getenv at the point of use)" -E \
    "(os\.Getenv|envOr|loadUpstreamCloudKey)\(\"$KEY\"" 'go-bridge/*.go' ':!go-bridge/*_test.go'
if [ -n "$FLAG" ]; then
    show "flag defined in main.go" -F "\"$FLAG\"," go-bridge/main.go
    show "flag passed by the init script" -F "--$FLAG " "$S"
fi
show "init script default line" -E "^$KEY=" "$S"
show "init script env forward" -F "env \"$KEY=\$$KEY\"" "$S"
# Only lines inside the secretEnvKeys map block count.
report "secretEnvKeys (secret only)" \
    "$(awk -v k="\"$KEY\":" -v f="$R" '/^var secretEnvKeys = map/ {in_map = 1}
        in_map && index($0, k) {print f ":" NR ":" $0}
        in_map && /^}/ {in_map = 0}' "$R")"
# A secretEnvKeys entry is not a save; drop "KEY": true, lines.
report "save path (router_admin, telegram, auth, dyndns)" \
    "$(git grep --untracked -n -F -e "\"$KEY\"" -- "$R" go-bridge/telegram.go go-bridge/auth.go go-bridge/https_dyndns.go 2>/dev/null |
        grep -v -E ":[[:space:]]*\"$KEY\":[[:space:]]*true,[[:space:]]*\$" || true)"
show "init-script tests (settings_persist_test.go)" -F "\"$KEY\"" go-bridge/settings_persist_test.go
show "systemd unit (only if named there)" -F "$KEY" go-bridge/tiiny-bridge.service
if [ -n "$FLAG" ]; then
    show "docs/CONFIGURATION.md" -E "$KEY|--$FLAG\`" docs/CONFIGURATION.md
else
    show "docs/CONFIGURATION.md" -F "$KEY" docs/CONFIGURATION.md
fi
show "CHANGELOG.md" -F "$KEY" CHANGELOG.md
show "docs/UPGRADING.md" -F "$KEY" docs/UPGRADING.md
if [ -n "$FIELD" ]; then
    show "JSON field in Go handlers" -F "\"$FIELD\"" "$R"
    show "JSON field in webui.html" -F "$FIELD" go-bridge/webui.html
    show "JSON field in Go tests" -F "$FIELD" 'go-bridge/*_test.go'
fi
