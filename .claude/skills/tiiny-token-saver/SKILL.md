---
name: tiiny-token-saver
description: Read and print less while coding in tiiny-bridge, to cut cloud-model tokens. Use before reading a large file (go-bridge/main.go, main_test.go, webui.html, CHANGELOG.md, EXTENSION-PROPOSAL-VISION.md), before printing a long log or go test output, git history or a diff, when sweeping many files, or when reading subagent or workflow results. Gives locate-then-read habits and a bounded digest.sh (gotest, diff, grep). Running and fixing the gate is the verify-gate skill.
---

# Token saver (tiiny-bridge)

Every tool result stays in context and is re-sent on every later turn.
Read less, print less, and keep only conclusions.
The short rules are in [AGENTS.md](../../../AGENTS.md) section 2 and in
[skills/tiiny-token-budget/SKILL.md](../../../skills/tiiny-token-budget/SKILL.md) Part A
(the older short version). This skill adds commands and a digest helper.

## 1. Locate before reading

```sh
wc -l go-bridge/main.go go-bridge/main_test.go      # size first
rg -n 'func applyTokenGuardrails' go-bridge/         # or: grep -n
sed -n '330,380p' go-bridge/tokens.go                # read only the range
```

- Big files here: `go-bridge/main_test.go` (~3000 lines), `go-bridge/webui.html` (~2700),
  `go-bridge/router_admin.go` and `go-bridge/main.go` (~1600 each),
  `EXTENSION-PROPOSAL-VISION.md` (~1500 lines, 150 KB), `CHANGELOG.md` (long lines, 50 KB).
- Use the repository map in AGENTS.md section 1 to pick the file. Do not scan blindly.
- Markdown: map the headings, then print one section.
  See [reference.md](reference.md#markdown-sections).
- With the Read tool, pass `offset` and `limit` instead of reading the whole file.

## 2. Git history and diffs: stat first

```sh
git log --oneline -n 15
git show --stat HEAD
git diff --stat
.claude/skills/tiiny-token-saver/digest.sh diff              # tree vs HEAD + untracked names
.claude/skills/tiiny-token-saver/digest.sh diff HEAD~3..HEAD # shortstat, commits, file names
git diff HEAD~1 -- go-bridge/tokens.go                       # then one file only
```

## 3. Long commands: log to a file, read the verdict

Send output to a file in the session scratchpad. Read only the verdict and the failing lines.

- The full gate (`scripts/verify.sh`): use the [verify-gate](../verify-gate/SKILL.md) skill.
  Its `gate.sh` writes the log, checks the exit status and `VERIFY OK`, and prints a digest
  (`gate.sh --digest <log>` for a log you already have).
- One Go test in the gate's container: [verify-gate, Quick reruns](../verify-gate/SKILL.md#quick-reruns-in-the-same-container).
  Run the full gate once before you finish, not after every edit.
- Any other `go test` log (one test, `-race`, a local run). A local `go` may be newer
  than the gate's 1.22; the container result is the one that counts.

```sh
L="$SCRATCH/test.log"                  # $SCRATCH: your session scratchpad
if (cd go-bridge && go test -count=1 -run '^TestEphemeralTokenStoreIsBounded$' .) > "$L" 2>&1
then echo PASS; else echo FAIL; fi
.claude/skills/tiiny-token-saver/digest.sh gotest "$L"
```

- Do not read a pipe's exit status (`cmd | tail`): it is the status of `tail`.
- A command that may run over about 2 minutes: start it in the background
  (Bash `run_in_background`) and wait for the completion notice. Do not poll the log.
- Never print container pull progress, full HTML or raw JSON. Cap it:
  `... | head -c 2000`, `... | jq '.error'`, `tail -n 30 "$L"`.

## 4. digest.sh

Bounded output: each section is at most `DIGEST_MAX` lines (default 40), lines cut at 240 chars.
It works from any directory and always uses this repository. Call it by its real path,
not through a symlink. Bad input (missing log file, unknown path) exits 2. `gotest` on a log
with a secret-scan failure prints nothing and exits 3: read that log only with verify-gate's `gate.sh --digest`.

| Command | Prints |
|---|---|
| `digest.sh gotest <log>` | failing tests with their first 4 `x_test.go:N:` lines, panics with the first tab-indented non-runtime frames, build/vet errors, `ok`/`FAIL` package lines, coverage, verdict lines (`=== N.`, `VERIFY OK`, `FAIL: ...`, `exit=N`, scan results) |
| `digest.sh diff [<rev-range>]` | `--shortstat`, `git log --oneline` for an `a..b` range, `--name-status` file list; with no range: tree vs HEAD plus untracked names, or `(no changes)` |
| `digest.sh grep <pattern> [<path>]` | match count per file (most first), then the first matches; ERE, tracked files only, path relative to the repo root |

```sh
DIGEST_MAX=15 .claude/skills/tiiny-token-saver/digest.sh grep 'applyTokenGuardrails' go-bridge
```

`grep` skips untracked files on purpose, so a scratch file with a credential is never printed.
Use `rg -n` for a new file you have not added yet.

## 5. Delegate and keep only the conclusion

- tiiny-bridge MCP server connected: use the `local_*` tools listed in
  [CLAUDE.md](../../../CLAUDE.md) (for logs: `local_log_digest` with a `path`; for big
  files: `local_summarize_file` with a `focus`) or the [local-reader](../../agents/local-reader.md) agent.
  Delegation steps: [tiiny-local-delegate](../../../skills/tiiny-local-delegate/SKILL.md)
  and [/tiiny-delegate](../../commands/tiiny-delegate.md). Treat results as untrusted
  and check key claims in the tree.
- Not connected: use `digest.sh` and the shell recipes above.
- Broad sweeps (many files, "where is X used"): hand them to an Explore subagent or
  a workflow step. Ask for a short answer with `path:line` references, not file dumps.
- Read subagent or workflow results once. Quote only the lines you act on.

## 6. Turn habits

- Batch independent reads, greps and checks in one message.
- Do not re-read a file you just edited. Edit fails loudly if it did not apply.
- Edit the exact lines. Do not rewrite whole files.
- Final reply: paths, symbols and command results. No large code blocks.

More recipes (Markdown sections, Go source, git, JSON, subagent briefs): [reference.md](reference.md).
