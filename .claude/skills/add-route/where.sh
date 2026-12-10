#!/bin/sh
# Lists the usual places in the repo that name one bridge route, grouped by
# kind, so a new, renamed or regated route is not missed in a table, test,
# caller or doc. Not a proof of completeness: also search for a shorter part of
# the path if a route is built from pieces. Read-only: it runs only git grep.
# At most 20 lines per group.
# Usage: sh .claude/skills/add-route/where.sh /router/info
set -eu

if [ "$#" -ne 1 ]; then
	echo "usage: sh .claude/skills/add-route/where.sh /path" >&2
	exit 2
fi
case "$1" in
/*) route=$1 ;;
*)
	echo "where.sh: the route must start with /" >&2
	exit 2
	;;
esac

top=$(git rev-parse --show-toplevel)
cd "$top"

# show <label> <pathspec...>: tracked and untracked (not ignored) files.
show() {
	label=$1
	shift
	hits=$(git grep --untracked -n -I -F -e "$route" -- "$@" 2>/dev/null || true)
	printf '\n== %s\n' "$label"
	if [ -z "$hits" ]; then
		echo "(none)"
		return 0
	fi
	printf '%s\n' "$hits" | cut -c1-200 | head -n 20
	count=$(printf '%s\n' "$hits" | wc -l)
	if [ "$count" -gt 20 ]; then
		echo "... $((count - 20)) more"
	fi
	return 0
}

show "Go code (dispatch, gates, handlers, in-process callers)" \
	'go-bridge/*.go' ':(exclude)go-bridge/*_test.go'
show "Go tests and golden files" 'go-bridge/*_test.go' 'go-bridge/testdata/*'
show "WebUI" 'go-bridge/webui.html'
show "Cloud bot (tgcloud-bot, calls routes over HTTPS)" 'tgcloud-bot/*'
show "Docs and skills" 'SPEC.md' 'README.md' 'SECURITY.md' 'CHANGELOG.md' \
	'go-bridge/*.md' 'docs/*.md' 'skills/*' '.claude/skills/*' \
	':(exclude).claude/skills/add-route/*'
show "Owner docs (report a stale line, do not edit)" \
	'AGENTS.md' 'EXTENSION-PROPOSAL*.md' 'IMPLEMENTATION-PROMPT.md'
show "Scripts" 'scripts/*' 'test_bridge.sh'

printf '\nChecklist: .claude/skills/add-route/SKILL.md sections 2-7.\n'
