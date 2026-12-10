#!/bin/sh
# Read-only helper for integrating worktree branches into a target branch.
# Usage:
#   sh .claude/skills/integrate-branches/pending.sh [TARGET]
#       Report every worktree: path, branch, uncommitted tracked changes and
#       the commits still to pick (oldest first). TARGET defaults to "main".
#   sh .claude/skills/integrate-branches/pending.sh --todo TARGET BRANCH
#       Print only the SHAs still to pick, oldest first, one per line.
# A commit is "still to pick" when "git cherry" marks it "+" and its subject is
# not already on TARGET since the merge base. A "+" commit whose subject is
# there was most likely picked with a conflict fix (the patch changed, so git
# cherry cannot match it); it is listed as "picked with changes?" instead.
# Nothing is changed. Exit 1 on any git error.
set -eu

MAX=40

git rev-parse --git-dir >/dev/null 2>&1 || { echo "FAIL: not a git repository" >&2; exit 1; }

need_branch() {
    [ -n "$1" ] && git rev-parse --verify --quiet "refs/heads/$1" >/dev/null || {
        echo "FAIL: no local branch named '$1'" >&2
        exit 1
    }
}

# classify TARGET BRANCH: one line per commit of BRANCH not in TARGET's history:
# "todo SHA SUBJECT", "changed SHA SUBJECT" or "applied SHA SUBJECT".
classify() {
    base="$(git merge-base "$1" "$2")" || { echo "FAIL: no merge base for $1 and $2" >&2; return 1; }
    on_target="$(git log --format=%s "$base..$1")" || return 1
    marks="$(git cherry "$1" "$2")" || { echo "FAIL: git cherry $1 $2" >&2; return 1; }
    printf '%s\n' "$marks" | while read -r mark sha; do
        [ -n "$sha" ] || continue
        subj="$(git log -1 --format=%s "$sha")"
        if [ "$mark" = "-" ]; then
            echo "applied $sha $subj"
        elif [ -n "$on_target" ] && printf '%s\n' "$on_target" | grep -qxF -- "$subj"; then
            echo "changed $sha $subj"
        else
            echo "todo $sha $subj"
        fi
    done
}

# list KIND LINES: print matching commits as "   <short-sha> <subject>", at most MAX.
list() {
    printf '%s\n' "$2" | grep "^$1 " | head -n "$MAX" | while read -r _k sha subj; do
        echo "   $(git rev-parse --short "$sha") $subj"
    done
}

count() { printf '%s\n' "$2" | grep -c "^$1 " || true; }

if [ "${1:-}" = "--todo" ]; then
    [ $# -eq 3 ] || { echo "usage: $0 --todo TARGET BRANCH" >&2; exit 2; }
    need_branch "$2"
    need_branch "$3"
    lines="$(classify "$2" "$3")" || exit 1
    printf '%s\n' "$lines" | grep '^changed ' | while read -r _k sha subj; do
        echo "note: $sha \"$subj\" looks picked with changes; check by hand" >&2
    done
    printf '%s\n' "$lines" | sed -n 's/^todo \([0-9a-f]*\) .*/\1/p'
    exit 0
fi

TARGET="${1:-main}"
need_branch "$TARGET"

# report_worktree <path> <branch-or-empty>
report_worktree() {
    wt="$1"
    br="$2"
    note=""
    case "$wt" in
        */copilot-worktrees/*) note="  [another tool's worktree: leave alone]" ;;
    esac
    if [ ! -d "$wt" ]; then
        echo "== $wt  missing (prunable): run git worktree prune only with owner OK"
        return 0
    fi
    dirty="$(git -C "$wt" status --porcelain --untracked-files=no | wc -l | tr -d ' ')"
    if [ -z "$br" ]; then
        echo "== $wt  (detached HEAD, not a branch: leave it alone)  tracked changes: $dirty$note"
        return 0
    fi
    echo "== $wt  branch: $br  tracked changes: $dirty$note"
    [ "$br" = "$TARGET" ] && return 0
    lines="$(classify "$TARGET" "$br")" || return 1
    todo="$(count todo "$lines")"
    changed="$(count changed "$lines")"
    applied="$(count applied "$lines")"
    if [ "$todo$changed$applied" = "000" ] && git merge-base --is-ancestor "$br" "$TARGET"; then
        echo "   already contained in $TARGET (ancestor); not picked by this run: leave alone unless the owner names it"
        return 0
    fi
    echo "   still to pick: $todo  picked with changes?: $changed  already applied: $applied"
    [ "$todo" -eq 0 ] || { echo "   to pick (oldest first, first $MAX):"; list todo "$lines"; }
    [ "$changed" -eq 0 ] || { echo "   picked with changes? check by hand:"; list changed "$lines"; }
}

path=""
branch=""
# "git worktree list --porcelain" prints one block per worktree, ended by a blank line.
git worktree list --porcelain | {
    while IFS= read -r line; do
        case "$line" in
            "worktree "*) path="${line#worktree }"; branch="" ;;
            "branch refs/heads/"*) branch="${line#branch refs/heads/}" ;;
            "") [ -z "$path" ] || report_worktree "$path" "$branch"; path="" ;;
        esac
    done
    [ -z "$path" ] || report_worktree "$path" "$branch"
}
