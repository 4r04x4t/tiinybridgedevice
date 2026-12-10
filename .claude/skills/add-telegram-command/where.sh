#!/bin/sh
# Show every Telegram command table, handler, locale key and test that names
# one command. Read-only: it only runs grep and awk on go-bridge/.
# Usage: sh .claude/skills/add-telegram-command/where.sh /hf_del
set -eu

[ "$#" -eq 1 ] || { echo 'usage: where.sh /command' >&2; exit 2; }
# The bot lower-cases the command word (tgNormalizeCommand), so do the same.
arg=$(printf '%s' "$1" | tr 'A-Z' 'a-z')
case $arg in
/*) cmd=$arg ;;
*) cmd="/$arg" ;;
esac
name=${cmd#/}
case $name in
'' | *[!a-z0-9_]*) echo "where.sh: '$cmd' is not a command word like /hf_del" >&2; exit 2 ;;
esac

root=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$root/go-bridge"

# block FILE VAR: print "line: text" of the Go table VAR (to its closing
# brace, or the start line alone when the table fits on one line).
block() {
	awk -v var="$2" '
		!on && $0 ~ "(^|[[:space:]])" var " *= " {
			on = 1
			print FNR ": " $0
			if ($0 ~ /}[[:space:]]*$/) exit
			next
		}
		on { print FNR ": " $0 }
		on && $0 ~ /^[[:space:]]*}[[:space:]]*$/ { exit }
	' "$1"
}

# table FILE VAR PATTERN...: report whether VAR names the command.
table() {
	file=$1 var=$2
	shift 2
	hits=$(block "$file" "$var" | grep -F "$@" || true)
	if [ -n "$hits" ]; then
		printf '%-26s %s\n%s\n' "$var" "$file" "$hits"
	else
		printf '%-26s %s: not listed\n' "$var" "$file"
	fi
}

q="\"$cmd\""
qa="\"$cmd "
echo "== tables for $cmd"
table telegram_admin.go tgUserCommands -e "$q"
table telegram_polling.go tgControlCommands -e "$q"
table telegram_commands.go tgCommandUsage -e "$q" -e "$qa"
table telegram_commands.go tgMenuCommands -e "\"$name\""
table telegram_i18n.go tgHelpSections -e "$q" -e "$qa"
table telegram_ext.go tgConfirmCommands -e "$q" -e "$qa"
table telegram_ext.go tgConfirmPrefixes -e "$qa"
table telegram_ext.go tgSecretCommands -e "$q"
table telegram_ext.go tgExtendedCommandMatchers -e "$q" -e "$qa"

echo "== handlers (non-test telegram*.go)"
grep -n -F -e "$q" -e "$qa" telegram*.go | grep -v '_test\.go:' || echo '(none)'

echo "== locale keys telegram.command.$name / telegram.menu.$name"
grep -n -F -e "\"telegram.command.$name\"" -e "\"telegram.menu.$name\"" locales/en.json locales/hu.json || echo '(none)'

echo "== test files naming $cmd"
grep -l -F -e "$q" -e "$qa" -- *_test.go 2>/dev/null || echo '(none)'
