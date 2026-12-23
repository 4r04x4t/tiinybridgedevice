---
name: verify-gate
description: Run and read this repo's verification gate (scripts/verify.sh) the safe way, and fix its common failures. Use before any git commit, after editing Go, shell or WebUI files, when the gate or CI fails (gofmt, go vet, a FAIL test, the secret scan, the interpreter policy check, the network guard), when one Go test must be rerun quickly, or when asked to "verify", "run the gate" or "run the tests". Gives a helper that keeps the long log out of the context and prints PASS/FAIL plus a short digest.
---

# Verify gate

`scripts/verify.sh` is the gate. Commit only when it exited 0 **and** its log
ends with `VERIFY OK`. A command chain that ignores the exit status once let a
gofmt failure through, so always check both.

## Run it (pick one)

Helper (recommended). It writes the full log to a file, prints `PASS`/`FAIL`,
the log path, a bounded digest on failure, and exits with the gate's status:

```sh
cd "$(git rev-parse --show-toplevel)"
L="${SCRATCH:?set SCRATCH to your scratch dir}/verify.log"
sh .claude/skills/verify-gate/gate.sh "$L"                  # run the gate
VERIFY_RACE=1 sh .claude/skills/verify-gate/gate.sh "$L"    # + race stage
sh .claude/skills/verify-gate/gate.sh --digest "$L"         # digest only, runs nothing
```

Set `SCRATCH` to your scratch directory first. Without a LOG argument the
helper uses a `mktemp` file under `$TMPDIR` (or `/tmp`). Exit 2 with
`gate: cannot write log` means the gate did not run at all; it is not a gate
failure. The digest is cut to 20 lines per section (it says how many more),
80 lines in total and 300 characters per line.

Plain pattern (same rules, no helper):

```sh
L="${SCRATCH:?set SCRATCH to your scratch dir}/verify.log"
if sh scripts/verify.sh > "$L" 2>&1; then echo PASS; else echo FAIL; fi
grep -q '^SECRET/EXPLOIT SCAN FAILED:$' "$L" && echo 'secret hits: use gate.sh --digest' || tail -n 8 "$L"
```

After a secret-scan failure (stage 2) the log holds the matched secret text.
Read it only with `gate.sh --digest`, which prints `path:line` and hides the
rest; never `tail`, `grep` or `cat` that log.

Do not pipe the gate into `tail`/`grep` and read the pipe's status: that is the
status of `tail`, not of the gate. The gate pulls a container image and runs the
full Go test suite, so it can take minutes; other agents may share the machine.

## Stages, in order (`scripts/verify.sh`)

The script is `set -eu`: the first failing stage stops it. The last `=== ` line
in the log is the stage that failed.

| Log header | What runs |
|---|---|
| `=== 1. Interpreter policy check ===` | `sh scripts/check-no-python.sh` |
| `=== 2. Secret & exploit scan ===` | `sh scripts/preflight-secrets-selftest.sh`, then `sh scripts/preflight-secrets.sh --tree` |
| `=== 3. Shell syntax checks ===` | `bash -n` (bash shebang) or `sh -n` on `scripts/*.sh`, `scripts/claude-tiiny`, `go-bridge/*.sh`, `test_bridge.sh`, `go-bridge/tiiny-bridge.openwrt`; a missing one fails |
| `=== 3b. Firmware build script tests (offline, stubbed tools) ===` | `sh scripts/test-build-script.sh` |
| `=== 4. Go fmt, vet, test, coverage, and MIPS build ===` | in `podman run --rm --no-hosts` with `docker.io/library/golang:1.22-alpine`, repo at `/repo`, workdir `/repo/go-bridge`: `gofmt -l .` (any file = fail), `go vet ./...`, `go test -count=1 -cover ./...`, `CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o /tmp/tb .`, then the router build check: an unstripped MIPS build must hold no PC runner symbol (`go tool nm` finds no `main.(*runnerServer)` method and none of `prepareRunner`, `readRunnerConfig`, `runRunnerCommand`, `killProcessGroup`, `startInProcessGroup`, `ttyApprove`, `newRunnerServer`, `serveRunner`, `executePCRunnerCommand`; a hit fails with `FAIL: the PC runner is linked into the router (MIPS) build`), and it prints `mips binary size` (plus the delta when `VERIFY_SIZE_BASELINE` names a file with an earlier size) |
| `=== 4b. Go vet and test on 32-bit int (GOARCH=386) ===` | same container with `GOARCH=386`: `go vet` and `go test -count=1`, so 32-bit `int` truncation fails on the host |
| `=== 5. Go race detector (VERIFY_RACE=1) ===` | only with `VERIFY_RACE=1`: read-only mount, `apk add gcc musl-dev`, `CGO_ENABLED=1 GOFLAGS=-buildvcs=false go test -race -count=1 ./...` |

Success ends with the line `VERIFY OK`.

Stage 3 does not check skill scripts such as this one; run `sh -n` on any
new shell file outside that list yourself.

## Quick reruns in the same container

From the repo root. Same image and flags as stage 4; output goes to a log.

```sh
L="${SCRATCH:?set SCRATCH to your scratch dir}/one-test.log"
if podman run --rm --no-hosts -v "$PWD:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'go test -count=1 -run "^TestSystemCommandsNeverRunInTests$" ./...' > "$L" 2>&1
then echo PASS; else echo FAIL; fi; tail -n 20 "$L"
```

Change the `-run` regex to your test name. Use `go vet ./...` or `gofmt -l .`
in the same `sh -c` for those stages alone. A green single test is not a green
gate: run the full gate before committing.

## Common failures

Short list; details, sources and examples are in [reference.md](reference.md).

- **gofmt needed for: X.go** - run `gofmt -w` in the same image (command in reference.md), then rerun the gate.
- **go vet / compile lines** (`./file.go:L:C: ...`) - fix the code; vet runs before tests.
- **`--- FAIL` / `panic:`** - rerun that test alone (above), fix, rerun the gate.
- **`network guard: blocked ...`** - a test reached a non-loopback address; use `httptest` servers or injected transports ([go-bridge-tests](../go-bridge-tests/SKILL.md)).
- **`system commands are disabled in tests`** - a test tried to start a host program; use the seams in [go-bridge-tests](../go-bridge-tests/SKILL.md); never call `exec` directly.
- **`SECRET/EXPLOIT SCAN FAILED`** - read the hits with `gate.sh --digest` only. A real secret: remove it, do not commit, and report `path:line` (never the value) to the owner. The `preflight-allow` marker is only for obviously fake test fixtures.
- **Interpreter policy check** - remove the file or the reference; see AGENTS.md invariant 11.
- **Shell syntax** - `sh -n file` (or `bash -n` for bash scripts) and fix the reported line.

## Before `git commit`

1. Gate PASS: exit 0 and the log ends with `VERIFY OK`.
2. Stage only the files you mean to commit, then scan the staged diff
   (no argument = staged mode). Its hits also carry the matched text, so
   keep them in a file and read them through the digest:
   `sh scripts/preflight-secrets.sh > "$L.staged" 2>&1; echo "exit=$?"`, and on
   a non-zero exit `sh .claude/skills/verify-gate/gate.sh --digest "$L.staged"`.
3. Follow the checklist in [AGENTS.md](../../../AGENTS.md) section 5 for anything the gate does not cover (for example `.md` links and English-only prose).

## Reading long logs

Do not `cat` the log. Use the `--digest` mode above, `tail -n 8`, or a
targeted `grep -n` (not after a secret-scan failure; see above). The digest
also accepts a log that ends with an extra `exit=N` line. For general log
and output habits see the
[tiiny-token-saver skill](../tiiny-token-saver/SKILL.md). When the Tiiny MCP server is
connected, the [local-reader agent](../../agents/local-reader.md) can digest a
log locally.
