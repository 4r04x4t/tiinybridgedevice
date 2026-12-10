# Verify gate: fixing failures

Reference for [SKILL.md](SKILL.md). All commands run from the repo root.
Keep output in a log file and check the exit status, as in SKILL.md.

## gofmt

Stage 4 runs `gofmt -l .` in `go-bridge/` and fails with
`FAIL: gofmt needed for:` followed by the file names. CI does the same check
(`.github/workflows/ci.yml`). Format with the gofmt of the same image, not a
different local Go version:

```sh
podman run --rm --no-hosts -v "$PWD:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  gofmt -l .
podman run --rm --no-hosts -v "$PWD:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  gofmt -w auth_limit.go main.go
```

Replace the file names with the ones the gate listed. Check `git diff --stat`
afterwards: gofmt must not touch files you did not mean to change.

## go vet and compile errors

Lines look like `./file.go:LINE:COL: message`. `go vet ./...` runs before
`go test`, so a vet failure means no test ran yet. Fix the code; do not
silence vet.

## Failing or panicking tests

Rerun the one test with the `-run` command in SKILL.md. Use `-count=1` (as
the gate does) so a cached result is not reported. `go test -v` prints more
per-test output if needed; keep it in the log file.

## Network guard and host programs (how to recognise them)

`TestMain` (`go-bridge/testmain_test.go`) refuses every non-loopback dial or
lookup. Each refusal prints `network guard: blocked <kind> <address>`. At the
end the run fails with
`FAIL: tests tried to reach non-loopback targets (use httptest servers or injected transports):`
and an indented list of targets, even when every test passed. The digest shows
that list. Do not weaken the guard.

`TestMain` also replaces the host-program seams, so a test that tries to start
a program gets `errSystemCommandsDisabled`
("system commands are disabled in tests",
`go-bridge/system_command_test.go`) instead.

How to write tests that pass the guard and the seams (`httptest` servers,
`stubRouterExec`, `captureSystemCommands`, `useStubPrograms`): see
[go-bridge-tests](../go-bridge-tests/SKILL.md).

## Secret and exploit scan

`scripts/preflight-secrets.sh` greps tracked files (`--tree`) or the staged
diff (no argument) for credential shapes (private key headers, cloud and
GitHub tokens, bot tokens, `hf_` / `sk-` keys, WireGuard private keys,
password-like assignments) and two exploit-content literals (`CONTENT_PATTERN`
in the script). In `--tree` mode (the gate) hits print as `path:line:text`; in
staged mode as the added diff line (`+text`) without a path, so locate it with
`git diff --cached -U0`. Either way the log holds the matched text: read a
gate log only with `gate.sh --digest`, which shows `path:line` (or a
placeholder for staged lines) and hides the rest of the log.

- A real secret: remove it from the working tree (use an env var or CLI flag
  instead), do not commit, then stop and report the `path:line` (never the
  value) to the owner. The owner rotates the credential and decides whether
  history must be scrubbed (AGENTS.md invariant 12). Never rewrite history,
  force-push or push yourself. Never mark it with `preflight-allow`.
- A test fixture that must look like a credential: prefer building the value
  at run time from harmless pieces, as `scripts/preflight-secrets-selftest.sh`
  does. Only an obviously fake value may carry the marker `preflight-allow` on
  the same line; every line with that marker is skipped in both modes.
- `SECRET SCAN SELFTEST FAILED` means the scanner itself broke; fix
  `scripts/preflight-secrets.sh`, not the self-test.
- Exit status 2 means git failed and nothing was scanned; that is never clean.

## Interpreter policy check

`scripts/check-no-python.sh` fails when git tracks a file with one of the
extensions it lists, or when any tracked text file names the banned
interpreter as a whole word, any case, with optional version digits (pattern
`WORD` in the script). A few rule documents are allow-listed in `ALLOW_FILES`.
Fix: delete the file, or rewrite the line (use Go stdlib or POSIX sh). Do not
add your file to `ALLOW_FILES`; that list is only for files that state the
rule. Note: the check uses `git ls-files` / `git grep`, so an untracked new
file is checked only after `git add`.

## Shell syntax and build-script test

Stage 3 picks `bash -n` when the first line names bash, else `sh -n`. Run the
same on the file it names. Stage 3b (`scripts/test-build-script.sh`) runs
`go-bridge/build-openwrt-wr1043nd-v1.sh` offline against stub programs; its
failures print `FAIL: <check>` and end with
`test-build-script: N check(s) failed`.

## Race stage

`VERIFY_RACE=1` adds stage 5. It installs `gcc` and `musl-dev` with `apk`, so
it needs network access for the container, and it is several times slower
than the normal tests. Run it after changes to locking or goroutines.
