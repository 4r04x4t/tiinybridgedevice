---
name: integrate-branches
description: Bring finished fix branches from git worktrees onto main in this repo with git cherry-pick, record them in CHANGELOG.md, docs/UPGRADING.md and docs/tasks/STATUS.md, then remove the worktrees. Use when asked to "merge" or "integrate the fix branches", to cherry-pick agent or worktree work onto main, when a cherry-pick stops on a conflict, when writing [Unreleased] CHANGELOG or UPGRADING entries for picked work, or when removing worktrees and their branches.
---

# Integrate worktree branches into main

Read [AGENTS.md](../../../AGENTS.md) first. This skill adds the git and docs steps only.
The gate is `sh scripts/verify.sh`; how to run and read it is in
[verify-gate](../verify-gate/SKILL.md). Doc formats are in [reference.md](reference.md).
A commit you write yourself (a fix in step 2c, the docs commit in step 3) follows
[commit-change](../commit-change/SKILL.md) (message rules, `check-staged.sh`).

Shell variables do not survive between tool calls. Set `B`, `C`, `SCRATCH` (your
session scratch dir) again in every command, and write SHAs as literals.

## Rules that never bend
- Work in the main checkout on `main`. Never `stash`, `reset`, `rebase`,
  `switch`/`checkout` another branch, `merge`, `push`, `commit --amend` or rewrite
  history. The owner pushes (IMPLEMENTATION-PROMPT.md, section 6).
- Never pick a range (`git cherry-pick A..B`): on a conflict, `--abort` then returns
  HEAD to before the whole command and drops the commits already picked in that run.
  Pick one commit per command, with `--no-commit`.
- Never drop the other side of a conflict. Both batches of work stay.
- Commit identity is `4r04x4t <4r04x4t@users.noreply.github.com>` (AGENTS.md invariant 9).
- No `Co-authored-by`, `Signed-off-by` or other trailer lines, and no `cherry-pick -x`.
- Conventional Commits, one concern per commit, e.g. `fix(telegram): ...`, `docs: ...`.
- Before every commit, scan the staged diff into a log (AGENTS.md invariant 12):
  `sh scripts/preflight-secrets.sh > "$SCRATCH/scan.log" 2>&1`. Hits hold the matched text:
  read that log only with `gate.sh --digest` ([verify-gate](../verify-gate/SKILL.md)).
  A commit whose content you wrote (conflict fix, docs) needs the gate's `VERIFY OK` and exit 0.
- Do not edit `AGENTS.md`, `EXTENSION-PROPOSAL.md`, `EXTENSION-PROPOSAL-VISION.md`
  or `IMPLEMENTATION-PROMPT.md`. They are owner-authored (owner's instruction).
- Remove only worktrees and branches you picked in this run and the owner named.
  Never anything under `~/copilot-worktrees/` or another tool's directory.

## 1. Pre-checks (read-only)
```sh
git config user.name; git config user.email
git status --short --untracked-files=no          # must print nothing
git rev-parse HEAD                                # note it: <start-sha>
sh .claude/skills/integrate-branches/pending.sh main
```
`pending.sh` lists each worktree, its branch, uncommitted tracked changes, and the
commits still to pick (at most 40 shown, plus counts). It marks another tool's
worktree, detached HEADs, missing (prunable) dirs and branches already contained in
main: leave all of those alone. A worktree with tracked changes is not finished:
stop and report it. Untracked files in the main checkout stay untouched.

Per branch, look before picking:
```sh
B=<branch>; git log --oneline "$(git merge-base main "$B")..$B"
git log --format='%h %an <%ae> | %cn <%ce>' "$(git merge-base main "$B")..$B"
git log --format=%B "$(git merge-base main "$B")..$B" | grep -inE '^[a-z-]+-by:' || echo "no trailers"
```
Wrong author or a trailer line: see "Fixing a message" below.

## 2. Pick, one branch at a time, one commit at a time
Fix the order first (oldest base first, or the order the owner gave) and keep it.
Write down each branch you pick; only those may be cleaned up later.

a. Gate the branch tip in its own worktree (its own `scripts/verify.sh`):
```sh
B=<branch>; SCRATCH=<scratch-dir>; WT=<worktree path from pending.sh>
if sh "$WT/scripts/verify.sh" > "$SCRATCH/verify-$B.log" 2>&1; then echo PASS; else echo FAIL; fi; tail -n 3 "$SCRATCH/verify-$B.log"
```
Go on only with PASS and `VERIFY OK`.

b. List what is left, then pick each SHA in that order:
```sh
sh .claude/skills/integrate-branches/pending.sh --todo main <branch>
C=<sha>; SCRATCH=<scratch-dir>; git cherry-pick --no-commit "$C"
git diff --cached --quiet && echo "empty: skip $C"     # already on main: no commit
sh scripts/preflight-secrets.sh > "$SCRATCH/scan.log" 2>&1 && git commit -C "$C"  # same message, author
```
Picked commits get the staged scan, not a full gate each: the gate already passed on
the branch tip (a) and runs on main after the branch (c), and each run takes
minutes on a shared machine. If the owner wants every commit gated, run the gate
before each `git commit`.

c. After the branch, run the gate on main (verify-gate). If it fails, fix the cause
in a new `fix(<area>): ...` commit after the gate passes. Never amend a picked commit.
`pending.sh --todo main <branch>` must print no SHA.

### On a conflict
```sh
git diff --name-only --diff-filter=U
```
1. Open each file. Keep both sides: main's change and the branch's change.
   Remove only the markers. For CHANGELOG.md keep both bullet lists, in the
   [Unreleased] block. For STATUS.md keep one row per ID and merge its cells.
2. `git add <file>` for each resolved file.
3. Run the gate (verify-gate). It must print `VERIFY OK` with exit status 0.
4. `sh scripts/preflight-secrets.sh > "$SCRATCH/scan.log" 2>&1 && git commit -C <sha>`.

A commit resolved this way has a new patch, so `git cherry` keeps marking it `+`.
`pending.sh` matches it by subject since the merge base and shows it as
"picked with changes?"; `--todo` leaves it out and prints a note. Check it by hand.

To give up on one pick, drop only its changes (main was clean before it; untracked
files stay), then report:
```sh
git restore --source=HEAD --staged --worktree -- .
```
`git cherry-pick --abort` does not apply: a `--no-commit` pick leaves no cherry-pick
in progress.

### Fixing a message (author or trailer)
```sh
C=<sha>; SCRATCH=<scratch-dir>; git cherry-pick --no-commit "$C"
git log -1 --format=%B "$C" | grep -viE '^[a-z-]+-by:' > "$SCRATCH/msg-$C"
[ -s "$SCRATCH/msg-$C" ] && sh scripts/preflight-secrets.sh > "$SCRATCH/scan.log" 2>&1 \
  && git commit -F "$SCRATCH/msg-$C"
```
Without `-C`, the author is the repo identity from `git config`.

## 3. Record the work
Check what the picked commits already changed:
```sh
git diff --stat <start-sha>..HEAD -- CHANGELOG.md docs/UPGRADING.md docs/tasks/STATUS.md
```
Add what is missing as one `docs: record the <areas> fixes` commit, like `fd018f7`,
after `VERIFY OK`. Formats and line-finding commands: [reference.md](reference.md).
- CHANGELOG.md: user-facing changes, `[Unreleased]` only (AGENTS.md invariant 7).
- docs/UPGRADING.md: only behaviour a user must act on or notice.
- docs/tasks/STATUS.md: status, commit SHAs, tests, live check for each ID touched.

## 4. Clean up
Only for a branch you picked in this run. One command, so nothing is lost between calls:
```sh
B=<branch>
WT=$(git worktree list --porcelain | awk -v b="branch refs/heads/$B" '/^worktree /{p=substr($0,10)} $0==b{print p}')
left=$(sh .claude/skills/integrate-branches/pending.sh --todo main "$B") || { echo "STOP: check failed"; exit 1; }
[ -n "$B" ] && [ -n "$WT" ] && [ -z "$left" ] || { echo "STOP: B or WT empty, or commits left: $(printf '%s\n' "$left" | grep -c .)"; exit 1; }
echo "$WT" | grep -q copilot-worktrees && { echo "STOP: another tool's worktree"; exit 1; }
git worktree remove "$WT" && git branch -D "$B"
```
`git worktree remove` refuses a worktree with changes; do not add `--force`.
Run `git worktree prune` only with the owner's OK.

## 5. Report
Branches picked (new SHAs from `git log --oneline <start-sha>..HEAD`), conflicts and
how both sides were kept, the gate tail, doc commits, worktrees removed and left.
Nothing is pushed.
