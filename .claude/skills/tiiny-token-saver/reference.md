# tiiny-token-saver reference

Extra recipes for [SKILL.md](SKILL.md). Run them from the repository root.

## Markdown sections

Map the headings first, then print one section.

```sh
grep -n '^## \|^### ' CHANGELOG.md | head -n 20
grep -nE '^## Part [A-Z]' EXTENSION-PROPOSAL-VISION.md
```

Print one `## ` section (stops at the next `## ` heading):

```sh
awk '/^## Part K/{p=1} p&&/^## /&&!/^## Part K/{exit} p' EXTENSION-PROPOSAL-VISION.md
```

`CHANGELOG.md` keeps one big `## [Unreleased]` section with `### Added`, `### Changed`,
`### Removed`, `### Fixed` and `### Security`. To add an entry, read only the end of
the subsection you need:

```sh
grep -n '^## \|^### ' CHANGELOG.md | head -n 8     # line numbers of the subsections
n=$(grep -n '^### Removed' CHANGELOG.md | head -n 1 | cut -d: -f1)
sed -n "$((n-6)),$((n-1))p" CHANGELOG.md           # the last lines before "### Removed"
```

AGENTS.md section 4 names `Part K` and `Part R` of `EXTENSION-PROPOSAL-VISION.md`.
Read only those parts when a rule points there.

## Go source

```sh
grep -n '^func ' go-bridge/tokens.go                 # outline of one file
grep -n '^func Test' go-bridge/budget_test.go        # test names for -run
rg -n 'callDevice\(' go-bridge/ --glob '!*_test.go' | head -n 20
```

Methods use a receiver, so search `func (b \*Bridge) callDevice`, or just the name
followed by `(`.

## Git

```sh
git log --oneline -n 20 -- go-bridge/telegram.go     # history of one file
git show --stat <rev>                                # what a commit touched
git show <rev> -- go-bridge/agent_jobs.go            # one file of that commit
git diff --stat main...HEAD                          # branch against main
```

## JSON and HTTP

```sh
curl -s -H "Authorization: Bearer <token>" http://127.0.0.1:11435/stats | jq -c . | head -c 1500
curl -s ... | jq '.error'                            # only the error object
curl -s ... | jq -r '.data[].id' | head -n 20        # only the ids
```

Never print a full HTML page. `go-bridge/webui.html` is embedded in the binary,
so check a route with `curl -s -o /dev/null -w '%{http_code}\n' <url>`.

## Briefs for subagents and workflow steps

A short brief gets a short answer. Ask for:

- the question in one sentence,
- the files or directories to look at (from the AGENTS.md section 1 map),
- the answer format: at most N lines, `path:line` references, no code dumps,
- what not to do (no edits, no full gate run) when that matters.

When the result comes back, keep the conclusion and the references you will use.
Re-check the one or two claims you act on with `grep -n` or `sed -n`.

## Long gate run

Use the [verify-gate](../verify-gate/SKILL.md) skill: `gate.sh` runs `scripts/verify.sh`,
keeps the log in a file and prints a digest. For extra detail from that log:

```sh
grep -n -A 5 'FAIL: gofmt needed' "$SCRATCH/verify.log"   # file list after a gofmt failure
.claude/skills/tiiny-token-saver/digest.sh gotest "$SCRATCH/verify.log"
```
