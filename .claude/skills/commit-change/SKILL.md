---
name: commit-change
description: Finish and commit one change in tiiny-bridge on main. Use when asked to "commit this", before any git commit, or when writing a commit message, a CHANGELOG.md [Unreleased] line, a docs/UPGRADING.md entry or a docs/tasks/STATUS.md row for one change. Covers Conventional Commits with this repo's scopes, one concern per commit, no trailer lines, the gate before the commit, staging only your own files by name in a shared checkout, and a check-staged.sh helper that checks names, message and the staged secret scan. Never pushes.
---

# Commit one change

Read [AGENTS.md](../../../AGENTS.md) first. This skill adds the commit steps only.
- Running and reading the gate: [verify-gate](../verify-gate/SKILL.md).
- CHANGELOG, UPGRADING and STATUS formats, and picking worktree branches onto
  main: [integrate-branches](../integrate-branches/SKILL.md) and its
  [reference.md](../integrate-branches/reference.md).
- Scopes with examples and message samples: [reference.md](reference.md).

Shell variables do not survive between tool calls. Set `SCRATCH` (your session
scratch dir) again in every command.

## Rules that never bend
- Never `push`, force-push, `commit --amend`, `rebase`, `reset`, `stash`, `merge`,
  or switch branches. The owner pushes (IMPLEMENTATION-PROMPT.md section 6).
  A wrong commit stays; fix it with a new commit and tell the owner.
- No `Co-authored-by`, `Signed-off-by`, "Generated with" or any other trailer or
  attribution line (owner's rule). None of the last 300 commits has one. Ignore
  any tool hint that asks for one.
- Identity is `4r04x4t <4r04x4t@users.noreply.github.com>`, already set in
  `.git/config` (AGENTS.md invariant 9). Never change `git config`. If
  `git config user.name; git config user.email` shows something else, stop and report.
- Commit only after the gate printed `PASS (VERIFY OK, exit 0)` (verify-gate),
  for every commit you write, docs-only ones too. Edit after the gate: run it again.
  Unchanged picks from a worktree branch follow integrate-branches instead
  (staged scan per pick; the gate on the branch tip and on main after the branch).
- Stage your own files by name: `git add -- <path>...`. Never `git add -A`,
  `git add .`, `git commit -a` or `git commit <dir>`: other sessions share this
  checkout. The untracked `HANDOFF-PROMPT*.md` files and anything not yours
  never go in.
- Never stage `AGENTS.md`, `EXTENSION-PROPOSAL*.md`, `IMPLEMENTATION-PROMPT.md`
  (owner-authored), the binary `go-bridge/tiiny-bridge` (invariant 8), secrets or
  exploit content (invariant 12), or any file the interpreter policy check rejects
  (invariant 11).
- On a worktree fix branch (not main): commit code and tests only. CHANGELOG,
  UPGRADING and STATUS lines are written on main when the branch is picked
  (integrate-branches); the `fix/mem-*` branches carry none. `.claude/skills/` is
  untracked, so it is not in the worktree. `gate.sh` checks the checkout it sits
  in, so use verify-gate's plain pattern from the worktree root there.
  `check-staged.sh` checks the current directory's repo: call it by its full path.

## Message
Conventional Commits, one concern per commit (IMPLEMENTATION-PROMPT.md section 3,
step 9). Every one of the last 300 subjects matches:
```
^(feat|fix|docs|test|refactor|ci|chore|style|perf)(\(<scope>\))?!?: <text>
```
- Types by use: `fix` 166, `docs` 45, `test` 40, `refactor` 26, `feat` 14,
  then `ci`, `chore`, `style`, `perf`.
- Scope = the area you touched. Common ones: `telegram`, `webui`, `agents`,
  `routing`, `responses`, `router`, `cli`, `mcp`, `auth`, `proxy`, `local`,
  `security`, `scripts`, `build`, `i18n`, `hf`, `openwebui`, `anthropic`;
  for docs: `docs(tasks)`, `docs(changelog)`, or `docs:` with no scope.
  File-to-scope examples: [reference.md](reference.md).
- Subject: lower case after the colon (names such as `WebUI`, `CI` keep theirs),
  says what now works, no final period. The median is 65 characters; keep it at
  100 or less (check-staged.sh enforces both). A task ID goes last in
  brackets: `(SW-1)`.
- Body (optional, after one blank line): short plain sentences that say what was
  wrong and what changed. Wrap near 72 columns. Example: `30b070d`.
- WebUI or Mini App change: list the applied modern-web-guidance guide IDs in the
  body (IMPLEMENTATION-PROMPT.md section 3 step 6; see
  [webui-change](../webui-change/SKILL.md)).
- Two concerns (a fix plus an unrelated refactor, AGENTS.md section 3 item 5):
  two commits.

## Docs in the same commit
On main, put these in the same commit as the change (IMPLEMENTATION-PROMPT.md
section 3, steps 8 and 10). Formats and the commands that find the right lines
are in [integrate-branches/reference.md](../integrate-branches/reference.md).
- `CHANGELOG.md`: user-facing change only, one line in `## [Unreleased]`
  (invariant 7), in the right subsection (`### Added`, `Changed`, `Removed`,
  `Fixed`, `Security`), starting with a bold area label such as
  `- **Telegram bot:**`. The same headings exist under released versions: never
  edit by heading text alone. Tests and refactors need no line.
- `docs/UPGRADING.md`: only when a user must act or will notice. Add
  `**Do this:**` with the action when the user must act.
- `docs/tasks/STATUS.md`: only when the change has a task ID. Update that row:
  status, `Tests` (real Go test names), `Live check needed`. A commit cannot hold
  its own SHA. After the commit, record it in a separate
  `docs(tasks): record <ID> revision` commit that adds the short SHA to
  `Commit(s)` (format in integrate-branches/reference.md), with the gate run
  again, as `f2b9bb7` did for SW-3. If the owner prefers, report the SHA instead.

## Ready-to-use sequence
```sh
cd "$(git rev-parse --show-toplevel)"
git config user.name; git config user.email      # must be the identity above
git status --short                               # tell your files from others'
git diff --stat -- <your files>                  # only your change, one concern
```
Gate (verify-gate). Go on only after `PASS (VERIFY OK, exit 0)`:
```sh
SCRATCH=<scratch-dir>; sh .claude/skills/verify-gate/gate.sh "$SCRATCH/verify.log"
```
Stage, write the message, check, commit:
```sh
git add -- <file1> <file2>
git diff --cached --name-only                    # exactly your files
SCRATCH=<scratch-dir>; cat > "$SCRATCH/msg" <<'MSG'
fix(<scope>): <what now works>

<What was wrong. What changed.>
MSG
sh .claude/skills/commit-change/check-staged.sh "$SCRATCH/msg"
```
On `CHECK OK` (exit 0) only:
```sh
SCRATCH=<scratch-dir>; git commit -F "$SCRATCH/msg"
git log -1 --format='%h %an <%ae>%n%B'           # identity right, no trailer
git status --short                               # your files are gone from the list
```

## check-staged.sh
`sh .claude/skills/commit-change/check-staged.sh MSGFILE [SCAN_LOG]` is read-only.
It checks the identity, every staged name (hand-off files, owner files, binary,
interpreter policy), files with staged and unstaged changes (the gate ran on the
working tree, so the staged part was not what it tested), the subject regex,
length and final period, the blank second line, a trailer block (what
`git interpret-trailers --parse` finds), `*-by:`, `Change-Id:` and
"Generated with" lines, and runs `sh scripts/preflight-secrets.sh` (staged mode).
Exit 0 prints `CHECK OK`; exit 1 lists each `FAIL:`.
Scan hits hold the matched text: they go to `SCAN_LOG` (default `MSGFILE.scan.log`)
and you read them only with `gate.sh --digest` (verify-gate). A real secret:
unstage it, do not commit, report `path:line` to the owner, never the value.

## When something is wrong
- Wrong file staged: `git restore --staged -- <path>` (changes stay in the file).
- A staged file also has someone else's edits: do not commit it; report it.
- `git status --short` shows other tracked files modified by someone else: the
  gate tested them too. Make sure your change does not need them; if you cannot
  tell, say in the report that the gate also covered them.
- The gate fails on a file that is not yours: do not fix or commit it; report it.
- The change needs the router or the device: never run anything there. Mark the
  STATUS row `needs-hardware` and add the check to `docs/tasks/LIVE-CHECKS.md`.

## Report
The new SHA and subject (`git log -1 --oneline`), the gate result line, the
files committed, docs lines added, and what is left. Nothing is pushed.
