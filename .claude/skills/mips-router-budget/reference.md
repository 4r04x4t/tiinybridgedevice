# MIPS pitfall catalogue (go-bridge)

Examples point at the code as of 2026-12-10. Line numbers drift; search by
the symbol name. Back to [SKILL.md](SKILL.md).

## 1. int is 32 bits

On `GOARCH=mips`, `int` holds -2,147,483,648 to 2,147,483,647.

### 1a. int64 -> int wraps

`int(x)` of an `int64` keeps the low 32 bits. A check that runs after the
conversion sees the wrapped value, not the one the client sent.

Example: `applyTokenGuardrails` in `go-bridge/tokens.go`:

```go
if cur := int(int64FromAny(val)); cur <= 0 || cur > maxOutputTokens {
```

`max_tokens: 4294967396` (2^32 + 100) becomes `100` on MIPS, passes the check,
and the original map value is forwarded unchanged. On amd64 it is clamped.
The same `int(int64FromAny(...))` shape appears in `agent_runtime.go`,
`anthropic_adapter.go`, `mcp.go`, `mcp_local_tools.go`, `router_admin.go`
and `responses_via_chat.go`. Find them all with:

```sh
rg -n 'int\(int64FromAny\(' go-bridge/ --glob '!*_test.go'
```

Safe shape: compare in `int64`, then convert the clamped value.

```go
n := int64FromAny(val)
if n <= 0 || n > int64(maxOutputTokens) {
    n = int64(maxOutputTokens)
}
cur := int(n) // now in range
```

### 1b. float64 -> int/int64 is undefined out of range

`int64FromAny` does `int64(x)` on a `float64`. The Go spec leaves a
non-constant float-to-integer conversion implementation-dependent when the
value does not fit. JSON allows `1e300`. Clamp the `float64` first when the
input is from a client.

`executeLocalGitLog` in `go-bridge/local_pc_tools.go` converts first and
clamps to 1..50 after; the clamp keeps the result in range whatever the
conversion produced, so it is safe, but clamping before is clearer.

### 1c. Decoding into an int field

`encoding/json` returns an `UnmarshalTypeError` when a number overflows the
target type. With an `int` field this happens only on 32-bit targets.
If the struct is part of a batch, the whole `Decode` call reports the error.

Example: `tgPhotoSize.FileSize` is `int` in `go-bridge/telegram.go`, and
`tgGetUpdates` (`go-bridge/telegram_send.go`) decodes the whole
`getUpdates` batch; on a decode error the poll loop does not advance
`offset`. Telegram photos are small, so this does not trigger today, but
the same shape with a large field would retry one batch forever. Other
Telegram fields already use `int64` (`UpdateID`, `MessageID`, `tgUser.ID`,
`tgChat.ID`; `FileSize` in `telegram_media.go`).

Rule: IDs, byte sizes, offsets, timestamps and token totals are `int64`.
Parse strings with `strconv.ParseInt(s, 10, 64)` (as `telegram.go` and
`tokens.go` do), not `strconv.Atoi`, when the value can be large.

## 2. 64-bit atomics

The old functions (`atomic.AddInt64`, `atomic.LoadUint64`, ...) need the
`int64` word to be 64-bit aligned. On 32-bit platforms only the first word
of an allocated struct is guaranteed to be aligned; a misaligned field
panics at run time on MIPS and works on amd64.

The repo uses the typed values, which align themselves:

- `var panicCount atomic.Int64` in `go-bridge/selfheal.go`
- `var flashInProgress atomic.Bool` in `go-bridge/router_admin.go`
- `globalLogLvl atomic.Value` in `go-bridge/logbuf.go`

No call of the old 64-bit functions exists in `go-bridge/`. Keep it so:

```sh
rg -n 'atomic\.(Add|Load|Store|Swap|CompareAndSwap)(Int64|Uint64)' go-bridge/
```

A mutex-guarded `int64` field is fine on MIPS.

## 3. time.Duration math

`time.Duration` is `int64` nanoseconds (max about 292 years). Multiplying a
client or config number by `time.Minute` can overflow. A shift whose left
operand is `int` (`x := 1 << n` or `int(1) << n`) overflows at n=31 on MIPS:
the width comes from the shifted operand, not from the shift count. Shift a
typed `int64` or `time.Duration` instead, as `exponentialBackoff` does
(`time.Duration(1<<exponent)`: the constant 1 becomes `time.Duration`).
Bound the input first:

- `agentTimeout` (`go-bridge/agent_runtime.go`): only 1..600 seconds.
- `parseRetryAfter` (`go-bridge/main.go`): at most 15 seconds.
- `exponentialBackoff` (`go-bridge/auth_limit.go`): shift capped at 8.
- `retryAfter` in `go-bridge/telegram_send.go` uses `max(..., 0)`.

## 4. Byte order

The router is big-endian; development hosts are little-endian.
`go-bridge/` has no `encoding/binary`, `unsafe` or `NativeEndian` use today.
For any new wire format, name the order (`binary.BigEndian` or
`binary.LittleEndian`) from the protocol spec and add a test with fixed
bytes, so the test passes on both hosts.

## 5. Memory

- Runtime: `GOMEMLIMIT=14MiB GOGC=400` from `go-bridge/tiiny-bridge.openwrt`.
  GOMEMLIMIT is a soft limit; live data above it makes the GC run
  constantly instead of failing.
- `/tmp` on the router is tmpfs in RAM (`go-bridge/tiiny-discovery.md`):
  files written there count against the same 32 MB.
- Request bodies: `http.MaxBytesReader` with `requestBodyCap` (`go-bridge/body_limit.go`; 4 MiB by default, 1 MiB on the router through `TIINY_MAX_BODY_BYTES`) in
  `handleBridgePreAuthPolicy` (`go-bridge/http_dispatch.go`); only
  `isLargeUploadPath` routes skip it, and they must stream. Covered by
  `TestOnlyStreamedUploadPathsSkipTheBodyLimit` and
  `TestSpeechRequestBodyIsCapped` (`go-bridge/auth_throttle_test.go`).
  Other caps: `tgMaxAsyncBodyBytes` (`telegram_async.go`), the firmware form
  limit in `router_admin.go`, `io.LimitReader(r.Body, 64*1024)` for small
  admin JSON in `router_admin.go`.
- Every store has a cap and a test; the full list is in
  `docs/tasks/BUDGET.md` ("Bounded state"). A row with `—` has no test yet.

### Whole-list work in a loop

`applyTokenGuardrails` in `go-bridge/tokens.go` trims the oldest turn per
step and, each step, builds a new slice of all remaining messages and
`json.Marshal`s every one in `estimateMessagesChars`. For n messages that is
about n^2/2 marshals and n slice copies. Better: marshal each message once,
keep the sizes in an `[]int`, subtract while dropping.

`trimLocalSessionMessages` (`go-bridge/local_session.go`) has a guard test
for exactly this: `TestLocalSessionTrimDoesNotRescanTheListForEveryDrop`
(`go-bridge/local_session_trim_test.go`). Add a similar test when you write
a trim loop.

### Regexps

Package-level `regexp.MustCompile` is the norm (`webtools.go`, `redact.go`,
`agent_redact.go`, `fallback.go`, `hf_wide.go`, `tool_adapter.go`).
`extractUnifiedDiff` in `go-bridge/local_hook.go` compiles its pattern on
every call; move such patterns to a package `var`. Patterns that come from
the request (`structured_output.go` schema `pattern`, `modeltest.go`
`Expect`) must be compiled per request; keep their input bounded.

## 6. Size

- Firmware partition: 8,192,000 bytes; flash erase block 65,536 bytes;
  overlay warning below 524,288 bytes (`FIRMWARE_PARTITION_SIZE`,
  `ERASE_BLOCK_SIZE`, `MIN_OVERLAY_SIZE`, `check_image_size` in
  `go-bridge/build-openwrt-wr1043nd-v1.sh`).
- Recorded stripped MIPS binary: 9,568,439 bytes (`docs/tasks/BUDGET.md`).
  The image fits because SquashFS compresses it; optional `USE_UPX=1`
  packs the binary (`upx -q --best --lzma`, same flags as
  `.github/workflows/ci.yml`).
- `-ldflags="-s -w"` strips symbols and DWARF; every build in the repo
  uses it.
- Growth sources to watch: new packages from the standard library pulled in
  for one helper (for example `text/template`, `net/http/pprof`, extra
  `crypto/*`), large `//go:embed` assets such as `webui.html`, big
  lookup tables.

## 7. qemu notes

- qemu-user passes the host errno for some socket errors, so error strings
  can read `errno 111` instead of `connection refused` (Go's MIPS table has
  ECONNREFUSED = 146). `TestResponsesViaChatUpstreamUnreachable` fails for
  this reason only.
- RSS read from `/proc/self/status` under qemu-user is the emulator
  process, not a router measurement. On-device numbers are still missing
  (`docs/tasks/BUDGET.md`, "Limitations").
- Tests that read `../README.md` or `../codex-config.example.toml` need the
  whole repository mounted; `qemu-test.sh` mounts it read-only.
