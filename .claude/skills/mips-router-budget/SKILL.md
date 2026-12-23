---
name: mips-router-budget
description: Keep go-bridge correct and small on the TL-WR1043ND v1 router (GOARCH=mips GOMIPS=softfloat, 32-bit int, big-endian, 32 MB RAM, 8 MB flash). Use when Go code converts JSON numbers to int, uses sync/atomic with 64-bit values or time.Duration math, adds a map, queue, cache or buffer, reads a request or reply body, or when binary size, firmware image size, GOMEMLIMIT/GOGC, RSS or testing under qemu-mips comes up.
---

# MIPS router budget (go-bridge)

The bridge runs on a TL-WR1043ND v1: 8 MB flash, 32 MB RAM
(`go-bridge/wr1043nd-v1-openwrt-22.03.5.md`). Go `int`, `uint` and pointers
are 32 bits there. Host tests on amd64 do not catch 32-bit bugs.

Related: deploy steps are in `skills/tiiny-bridge-ops/SKILL.md`; run the
gate with [verify-gate](../verify-gate/SKILL.md) (`AGENTS.md` section 5);
write bound tests with [go-bridge-tests](../go-bridge-tests/SKILL.md); digest
long test logs with [tiiny-token-saver](../tiiny-token-saver/SKILL.md);
recorded numbers and every bounded store are in `docs/tasks/BUDGET.md`.
Pitfall catalogue with repo examples: [reference.md](reference.md).

## Target

| Setting | Value | Source |
|---|---|---|
| Build | `CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w"` | `scripts/verify.sh`, `go-bridge/build-openwrt-wr1043nd-v1.sh` (`GO_MIPS_BUILD`) |
| Toolchain | `docker.io/library/golang:1.22-alpine`, `go 1.22` | `go-bridge/go.mod` (go 1.22); `scripts/verify.sh`, `GO_IMAGE` in the build script (image) |
| Runtime | `GOMEMLIMIT=14MiB GOGC=400` | `go-bridge/tiiny-bridge.openwrt` (procd env) |
| Body cap | `--max-body-bytes` / `TIINY_MAX_BODY_BYTES`: 4 MiB by default, 1 MiB in the init script, every route except streamed uploads; route mode `cloud` keeps 4 MiB for bodies streamed to the cloud unread | `go-bridge/body_limit.go` (`requestBodyCap`), `go-bridge/http_dispatch.go` (`isLargeUploadPath`) |
| Decoded JSON values | `--max-json-values` / `TIINY_MAX_JSON_VALUES`: body cap / 16 (65,536 at 1 MiB), an object counts 4 (`jsonObjectWeight`); counted before a client body is decoded into maps on the inference proxy, `/v1/responses` (translate), web-tools chat, `tiiny-agent:*`, `/anthropic/v1/messages`, detached Telegram jobs, `/mcp` and `/router/hf/ollama/chat`; more get 413 | `go-bridge/json_budget.go` (`refuseTooManyJSONValues`, `decodeJSONWithin`) |
| Firmware partition | 8,192,000 bytes (`0x7d0000`) | `FIRMWARE_PARTITION_SIZE` in the build script |

## Checklist for a change in go-bridge/*.go

1. **JSON numbers.** `encoding/json` gives `float64` in `map[string]any`.
   Clamp while the value is still `float64` or `int64`, then convert to `int`.
   `int(int64FromAny(v))` wraps on 32-bit. Keep counters, byte sizes, IDs and
   offsets as `int64` (see `tgUser.ID`, `hf_wide.go` sizes).
2. **Struct fields.** A JSON field that can exceed 2^31-1 must be `int64`.
   Decoding a bigger number into `int` fails the whole `Decode` on MIPS only.
3. **Atomics.** Use `atomic.Int64` / `atomic.Uint64` / `atomic.Bool` types
   (as `selfheal.go` and `router_admin.go` do). Do not add `atomic.AddInt64`
   on plain `int64` fields: on 32-bit they must be 64-bit aligned.
4. **Durations.** Bound the number before `time.Duration(n) * unit`
   (`agentTimeout`, `parseRetryAfter`, `exponentialBackoff` do this).
5. **Byte order.** Use `encoding/binary.BigEndian` / `LittleEndian` by name.
   Never `unsafe` casts or `NativeEndian`; the router is big-endian.
6. **Bounded state.** Every new map, slice queue, channel, cache or job list
   gets a constant cap, an eviction rule and a test that adds cap+N items
   (pattern: `TestEphemeralTokenStoreIsBounded` in `go-bridge/budget_test.go`;
   test rules: [go-bridge-tests](../go-bridge-tests/SKILL.md)).
   Add a row to the tables in `docs/tasks/BUDGET.md`.
7. **Bodies.** Read with `io.LimitReader` / `http.MaxBytesReader`; stream
   uploads (`AGENTS.md` invariant 4). No `io.ReadAll` of an unbounded body.
   Budget the decoded size too, not just the bytes: on 32-bit, 1 MiB of small
   values decodes to up to 26 MiB of heap. Before decoding a client body into
   `map[string]any`, call `b.refuseTooManyJSONValues` (or `decodeJSONWithin`);
   when only validity matters, use `json.Valid` instead of a decode.
8. **Allocation in loops.** No `json.Marshal` or slice copy of the whole
   message list per loop step (the context-trim loop in `go-bridge/tokens.go`
   is the known example). Compile regexps once at package level.
9. **Goroutines.** Each one has an exit path and a slot limit; NPU work stays
   behind `npuSem` (capacity 1, `go-bridge/main.go`).
10. **Size.** No new dependency (stdlib only). Large embedded assets and new
    packages grow the binary; measure before and after (below).

## Commands

All from the repository root. Cap output (`AGENTS.md` rule 2).

Stripped MIPS binary size (same command as `docs/tasks/BUDGET.md`):

```sh
podman run --rm --no-hosts \
  -v "$PWD:/src:Z" -w /src/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat \
    go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o /tmp/tiiny-bridge-mips . &&
    stat -c "mips_bytes=%s" /tmp/tiiny-bridge-mips'
```

Compare with the recorded 9,437,367 bytes (2026-12-23) in `docs/tasks/BUDGET.md`; say the
difference in the report.

Budget tests (RSS under five streams, bounded SSE lines, token store):

Output goes to a log; check the exit status, never a pipe's status.

```sh
L="${SCRATCH:?set SCRATCH to your scratch dir}/budget.log"
if podman run --rm --no-hosts \
  -v "$PWD:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  go test -count=1 \
    -run 'Test(RouterBudgetWithFiveConcurrentStreams|ProxyStreamLongLineUsesBoundedReader|EphemeralTokenStoreIsBounded)$' ./... > "$L" 2>&1
then echo PASS; else echo FAIL; fi
.claude/skills/tiiny-token-saver/digest.sh gotest "$L"
```

Tests as a 32-bit big-endian binary under qemu-mips, with
`GOMAXPROCS=1 GOMEMLIMIT=14MiB GOGC=400` (golang:1.22-bookworm container,
installs `qemu-user` with apt-get, repo mounted read-only). Optional
argument: a `-test.run` regex.

```sh
L="${SCRATCH:?set SCRATCH to your scratch dir}/qemu.log"
if sh .claude/skills/mips-router-budget/qemu-test.sh > "$L" 2>&1; then echo PASS; else echo FAIL; fi
grep -E '^(--- FAIL|FAIL|PASS)|panic:|^qemu-test:' "$L" | head -n 40
```

Exit 0 means every selected test passed. On FAIL, a `qemu-test:` line names
the step (apt-get, build, tests); for apt-get or build, read
`tail -n 30 "$L"`. The whole suite takes about a minute; run it in the
background if unsure. `TestResponsesViaChatUpstreamUnreachable` is skipped by
default (`SKIP_REGEX`): under qemu-user it gets `connect: errno 111` instead
of `connection refused` (qemu passes the host errno; ECONNREFUSED is 146 on
MIPS). Set `SKIP_REGEX=` to run it. Any other failure is real.

Firmware image size (bash script, no download for this mode):

```sh
go-bridge/build-openwrt-wr1043nd-v1.sh --check-image PATH/TO/sysupgrade.bin
L="$SCRATCH/build-script.log"   # offline tests of the build script
if sh scripts/test-build-script.sh > "$L" 2>&1; then echo PASS; else echo FAIL; fi; tail -n 15 "$L"
```

`--check-image` fails when the image is larger than the partition and warns
when less than 512 KiB is left for the overlay. A full image build downloads
the ImageBuilder (about 150 MB); run it only when asked. `USE_UPX=1` packs
the binary; it is not verified on the device (`docs/tasks/BUDGET.md`).

Full gate before finishing (it includes the MIPS build):
`sh .claude/skills/verify-gate/gate.sh "$SCRATCH/verify.log"`; see
[verify-gate](../verify-gate/SKILL.md).

## Report

State: MIPS binary bytes before/after, new caps and their tests, qemu result
(or "not run"), and any `int` conversion you added and how it is clamped.
"Before" is the number recorded in `docs/tasks/BUDGET.md`, or a build of
`git worktree add "$SCRATCH/base" HEAD`; never stash or check out in the
working tree. Remove it after with `git worktree remove "$SCRATCH/base"`.
