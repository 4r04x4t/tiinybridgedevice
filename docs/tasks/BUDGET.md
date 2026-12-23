# Router resource budget

## Scope

These measurements were collected on 2026-12-10 in the repository's Go 1.22 Alpine verification container. They use local fake upstreams and do not contact Tiiny hardware, OpenWebUI, Telegram, HuggingFace, or any external service.

The RSS numbers cover the Go test process containing the bridge and fake HTTP server. They are development-host measurements, not on-device TL-WR1043ND measurements, and they vary from run to run; the table gives the range of three runs. Production NPU inference remains serialized by `npuSem`; the budget test temporarily allows five concurrent in-process slots so that five streaming requests overlap.

## Measured results

| Item | Result |
|---|---:|
| Stripped Linux MIPS soft-float binary | 9,568,439 bytes (9.13 MiB) |
| Idle RSS with bridge and fake upstream ready | 10,776 to 12,668 KiB |
| RSS with five active fake SSE streams | 13,432 to 18,484 KiB |
| RSS increase during the five-stream load (per run) | 2,656 to 5,824 KiB |
| Goroutines before load | 3 |
| Goroutines while five streams are active | 28 |
| Goroutines after stream completion and cleanup | 3 |

The three runs reported idle / load RSS of 10,776 / 13,432 KiB, 12,668 / 16,452 KiB and 12,660 / 18,484 KiB. The fake streams each emit 128 SSE data events before waiting for a shared release. The active-load measurement is taken only after all five streams have reached the upstream and flushed data.

## Router readiness probes

Measured on 2026-12-10 on the development host for the TL-WR1043ND v1 (MIPS 32-bit big-endian soft-float, about 7.9 MB of RAM free for the bridge on stock OpenWrt 22.03.5). Nothing ran on the router. Sizes are for Go 1.22 with `-ldflags="-s -w"`; the SquashFS figures come from `mksquashfs` 4.5.1 with `-comp xz -b 262144`, as in the firmware image. Memory figures come from the real stripped binary built for `GOARCH=386` (32-bit, like the router) with `GOMAXPROCS=1 GOMEMLIMIT=14MiB GOGC=50`, run on loopback against a fake device; `RssAnon` is the memory that cannot be evicted, while the binary's text and read-only data are file-backed and come from SquashFS on the router.

| Item | Result |
|---|---:|
| Stripped MIPS soft-float binary, code of 2026-12-10 | 9,633,975 bytes (9.19 MiB) |
| Stripped MIPS soft-float binary, base `fd018f7` plus the router-readiness fixes of this batch | 9,699,511 bytes (9.25 MiB) |
| Stripped MIPS soft-float binary, main at `6e5ba46` (with the external MCP gateway and the `hf.co/` route fixes; the PC runner is not in this build) | about 10.35 MB |
| Same binary in an XZ SquashFS (code of 2026-12-10) | 2,398,646 bytes (2.29 MiB) |
| Binary running on the router (build of 2026-12-08/09), stripped / in SquashFS | 7,798,967 / 1,970,818 bytes |
| `-gcflags=-l` (no inlining in the main package only), stripped / in SquashFS | 9,240,759 / 2,311,458 bytes (−87,188 bytes of SquashFS) |
| Stripped MIPS binary at `770ea96` (fix/router-load base) | 10,354,871 bytes |
| Same, with the --cli client, the local-mode hook and the local PC tools left out by build tags (`!mips && !mipsle`) | 10,223,799 bytes (−131,072) |
| Stripped MIPS binary of 2026-12-23 with `-gcflags=-l -tags nethttpomithttp2` (no HTTP/2 code) | 9,437,367 bytes |
| Same, plus `-gcflags=-l` for the main package (now the default in the gate, CI and the firmware build) | 9,765,047 bytes (−458,752; −589,824 in all) |
| For comparison only: `-gcflags=all=-l` (not used: it also turns off inlining in the runtime and the standard library) | 9,044,151 bytes |
| UPX 5.2.0 `--best --lzma`, file / anonymous RAM filled at every start | 2,196,316 bytes / 9,824,012 bytes (RW segment `MemSiz`); does not fit |
| `RssAnon` idle (30 s) | 840 KiB |
| `RssAnon` after loading the WebUI | 1,084 KiB |
| `RssAnon` peak with five streams, production NPU slot (1 active, 4 queued) | 1.68 to 1.70 MB (one run: 3.39 MB) |
| `RssAnon` peak with five truly concurrent streams | 1.90 to 1.91 MB |
| Go heap in use (`HeapAlloc`) idle / five streams | 159 kB / 507 kB |
| One 1,000,000-byte chat body | live heap 3 MB, `RssAnon` 5.75 MB 3 s later |
| One 4,000,000-byte chat body (allowed by the 4 MiB cap) | live heap 15 MB, `VmHWM` 24,192 KiB: more than the router has |
| Decoding 1 MiB into `map[string]any` on 386, no value limit (values counted one each) | live heap +13.5 MiB for empty messages (349,527 values), +26.1 MiB for one-key objects `{"a":1}` (262,146 values), +7.8 MiB for `{"role":"user","content":"x"}` (104,858 values) |
| Decoding up to 1 MiB at the router's value limit (65,536, an object counting as 4) on 386, body padded to 1 MiB with one string | live heap +3.8 MiB for nested one-key objects `{"a":{"a":...}}` (the worst shape: about 2.9 MiB from 16,000 objects that fit in 96 KB of body, the rest the 0.9 MiB padding string), +3.5 MiB for one-key objects `{"a":1}`, +3.2 MiB for two-key messages, +2.7 MiB for nine-key objects, +2.2 to 2.4 MiB for strings, numbers, empty or nested arrays, +1.6 MiB for empty objects (`TestDecodeAtTheJSONValueLimitStaysBounded`). With every object counted as one value, nested one-key objects added +12.5 MiB and one-key objects +7.3 MiB |
| Estimated router `RssAnon` idle / five streams | about 0.9 to 1.2 MB / about 1.8 to 3.5 MB |
| Tests on MIPS under `qemu-mips` 7.2 (code of 2026-12-10) | 1,426 run, 1,425 passed, 1 failed (`TestResponsesViaChatUpstreamUnreachable`, a qemu errno artefact), 0 skipped; 32 s, 42 s on one CPU with `GOMAXPROCS=1` |
| Tests on MIPS under `qemu-mips` 7.2 (same base and batch) | 1,496 run (693 top-level), all passed, 0 skipped; 27 s |
| Tests on amd64 (code of 2026-12-10) | 1,426 run, all passed; 17 s |
| MIPS test binary (not stripped) | 17,211,158 bytes (same base and batch: 17,528,619 bytes) |

The large-body rows show that one request at the current 4 MiB body cap needs more memory than the router can give. The gate runs the whole suite with `GOARCH=386` as well (stage 4b), so a narrowing `int` conversion that truncates on the router fails a test on the development host.

The decode rows show why the body cap alone does not bound memory: a body of many small values decodes to up to 26 times its size on 32-bit. `--max-json-values` (body cap / 16 by default, 65,536 on the router) refuses such a body with `413` before it is decoded; the count is one pass over the bytes already read and allocates nothing (`TestCountJSONValuesDoesNotAllocate`). A decoded object with members costs about 190 bytes on 32-bit (map header and one bucket) and every other value 25 to 40, so an object counts as 4 values (`jsonObjectWeight`); with that, no shape decodes to more than about 3 MiB at the router's limit, plus the body bytes kept as strings. Ordinary chats are far from the limit (4,000 turns of 200 characters count about 24,000). The limit holds per request, not in total: `/anthropic/v1/messages` decodes its body before it waits for the inference slot, and the router's 1 MiB body budget lets about ten bodies of 96 KB wait at once, each with up to about 3 MiB decoded (about 30 MiB together); `/mcp` takes neither the body budget nor a slot before it decodes. Bounding the decoded heap across requests (a shared value budget like the body budget, or a lower router default) is an open owner decision; `TIINY_MAX_JSON_VALUES=32768` in the init script halves the decoded heap per request. `/anthropic/v1/messages/count_tokens` no longer decodes its body at all: it checks it with `json.Valid` (one call allocated 25.7 MB for a 512 KiB body of empty objects before, on amd64; `TestCountTokensDoesNotDecodeTheBody` now bounds it at 4 MiB) and waits for the body budget like `/anthropic/v1/messages`.

Under `qemu-mips` a refused connect reads `connect: errno 111` (the host's errno, untranslated) instead of `connection refused`. The log classification in `go-bridge/logbuf.go` matches the error text, so under qemu-user such a dial is logged as `io_error` instead of `upstream_refused` (5 `upstream_refused` lines on amd64, 0 under qemu). A real MIPS kernel returns its own `ECONNREFUSED` (146), which Go prints as `connection refused`, so the router is not affected and the code is unchanged.

## Reproduction

MIPS binary:

```sh
podman run --rm --no-hosts \
  -v "$PWD:/src:Z" -w /src/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat \
    go build -gcflags=-l -tags nethttpomithttp2 -ldflags="-s -w" -o /tmp/tiiny-bridge-mips . &&
    stat -c "mips_bytes=%s" /tmp/tiiny-bridge-mips'
```

RSS, streaming load, post-load goroutines, bounded SSE lines, and token-state cap:

```sh
podman run --rm --no-hosts \
  -v "$PWD:/repo:Z" -w /repo/go-bridge docker.io/library/golang:1.22-alpine \
  go test -count=1 -v \
    -run 'Test(RouterBudgetWithFiveConcurrentStreams|ProxyStreamLongLineUsesBoundedReader|EphemeralTokenStoreIsBounded)$' ./...
```

The complete gate remains:

```sh
sh scripts/verify.sh
```

## Bounded state

Each bound is a constant in the code; the last column names the test that exercises it, or `—` where no test does.

### Requests and replies

| State | Bound | Coverage |
|---|---:|---|
| Non-upload request bodies | `--max-body-bytes` / `TIINY_MAX_BODY_BYTES` through `http.MaxBytesReader`: 4 MiB by default, 1 MiB in the OpenWrt init script; a larger body gets `413`. Bodies that route mode `cloud` streams to the cloud unread keep 4 MiB, as they are never held in memory | `TestOnlyStreamedUploadPathsSkipTheBodyLimit`, `TestSpeechRequestBodyIsCapped`, `TestBodyOverTheConfiguredCapGets413`, `TestStreamedCloudRouteKeepsTheBuiltInCap`, `TestBufferedCloudRouteOverTheCapGets413` |
| JSON values in a decoded request body | `--max-json-values` / `TIINY_MAX_JSON_VALUES`: body cap / 16 by default (65,536 on the router), an object counting as 4, counted without allocating before the decode; more get `413` | `TestDerivedLimitRefusesAOneMiBBodyOfEmptyMessages`, `TestProxyRefusesTooManyJSONValuesBeforeForwarding`, `TestAnthropicMessagesRefuseTooManyJSONValuesInTheAnthropicShape`, `TestDecodeAtTheJSONValueLimitStaysBounded` |
| `/anthropic/v1/messages` and `/anthropic/v1/messages/count_tokens` bodies read and not yet answered (one shared budget) | the body cap in total; a request that does not fit waits unread, a chunked body reserves the whole budget, and a `claude-*` request sent on to the cloud gives its share back once the cloud has the request. A declared `Content-Length` over the cap is refused with `413` before any wait. `/v1/responses` (translate), the proxy and the `/v1/chat/completions` web-tools handler read only after taking the inference slot, and a body the handler has read is handed to the proxy without a second copy | `TestLargeAnthropicBodyIsNotReadWhileTheBudgetIsTaken`, `TestResponsesBodyIsNotReadWhileTheSlotIsBusy`, `TestWebToolsChatBodyWaitsForTheInferenceSlot`, `TestWebToolsChatBodyIsHandedToTheProxyOnce`, `TestDeclaredOverCapBodyGets413WithoutWaiting`, `TestAnthropicCloudPassthroughReturnsTheBudgetOnceSent` |
| SSE/NDJSON parser line fragments | 32 KiB | `TestProxyStreamLongLineUsesBoundedReader` |
| Upstream JSON reply held for normalisation | 4 MiB; a larger reply is passed through unchanged | `TestProxyPassesOversizedJSONThroughUnchanged` |
| Upstream error body | 256 KiB | `TestProxyBoundsUpstreamErrorBodies` |
| Device control-plane reply | 4 MiB, and a 5-minute deadline when the caller has none | `TestCallDeviceBoundsReplySize`, `TestCallDeviceGivesUpOnAStalledReply` |
| HuggingFace import error reply from the device | 256 KiB | `TestRouterHFImportBoundsDeviceErrorReplies` |
| Cloud usage line kept for accounting | 8 KiB | `TestCloudUsageRecorderKeepsBoundedLine` |
| MCP message | 4 MiB | — |
| Admin requests at once | 2; long requests have their own slots: 1 model pull, 3 log streams, 2 import event streams | `TestOpenStreamsDoNotBlockModelPulls`, `TestLogStreamsHaveTheirOwnSmallLimit` |
| TiinyOS UDP discovery relay | 8 packets at once; the rest is dropped | `TestUDPDiscoveryRelayIsBounded` |

### Tokens, logs and counters

| State | Bound | Coverage |
|---|---:|---|
| Ephemeral client tokens | 256 live entries; oldest expiry evicted | `TestEphemeralTokenStoreIsBounded` |
| Auth failure entries | 256; oldest entry evicted | `TestAuthFailureLimiterIsBounded` |
| Log ring buffer | 250 lines / 128 KiB | `TestRingLogBufferTrimsAndNotifies` |
| Audit records | 100 admin records and 64 denials in separate rings; a run of identical denials is one record with a count; each field 160 bytes | `TestLogAndAuditHandlersUseBoundedState`, `TestAuditWANBlockFloodKeepsAdminRecords`, `TestAuditDistinctDenialsStayInTheirOwnRing`, `TestAuditRecordFieldsAreBoundedAndPrintable` |
| Audit file (`audit.jsonl` on flash, only with `--audit-persist`) | admin records only; 32 queued records (the rest counted in one `audit_dropped` line), 8 KiB per write, one write per 2 minutes and at most 30 an hour, plus one final flush at shutdown that the hourly limit does not refuse (at most 32 records); rotated at 16 KiB into `audit.jsonl.1` (32 KiB in all); at start at most 16 KiB from the end of each file is read back | `TestAuditPersistOffWritesNothing`, `TestAuditPersistRateLimited`, `TestAuditPersistRateLimitedDroppedMarker`, `TestAuditPersistRotatesAndCaps`, `TestAuditReloadTailAfterRestart`, `TestAuditPersistDisabledWhenStateDirUnusable`, `TestAuditShutdownFlushIgnoresHourlyBudget` |
| Per-client usage counters | 256 client entries, including cloud counters | `TestCloudBudgetStatsAndAlerts` |
| Route modes and aliases | 256 clients, 256 aliases, 4 MiB state file | `TestRouteStorePersistsAndDropsExpired` |
| Prompt presets (`presets.json` on flash) | 32 presets, 32 KiB each; file 128 KiB, a larger file is ignored at start | `TestPresetFileStaysWithinItsFlashBudget`, `TestPresetLargerThanItsSavedCapIsRefused`, `TestPresetStateDropsEntriesTheAPIRefuses`, `TestStateFilesOverTheFlashBudgetAreIgnored` |
| Outgoing webhooks (`webhooks.json` on flash) | 16 webhooks, 16 KiB each; file 64 KiB, a larger file is ignored at start | `TestWebhookFileStaysWithinItsFlashBudget`, `TestWebhookLargerThanItsSavedCapIsRefused`, `TestWebhookStateDropsEntriesTheAPIRefuses`, `TestStateFilesOverTheFlashBudgetAreIgnored` |
| Drop log lines when a state file loads | 8 per file, the rest in one summary line | — |
| Batch jobs | 10 | — |
| Research jobs and model-test runs | 10 each; the oldest is dropped | — |

### Agents and local sessions

| State | Bound | Coverage |
|---|---:|---|
| Agent run traces | 50 runs; per record: task 8 KiB, one step output 1 KiB, result 16 KiB, error 512 bytes | `TestAgentTraceRecordsAreBounded`, `TestAgentTraceCutsUpstreamErrorBodies` |
| Agent loop | at most 12 steps, 4 tool calls per model reply, nesting depth 3, tool output 8,000 bytes | `TestAgentTraceRecordsAreBounded`, `TestAgentSafetyRules` |
| Finished agent jobs | 20, in memory and on flash; older ones are deleted with their file; a checkpoint is read up to 512 KiB | `TestFinishedAgentJobsAreEvictedWithTheirFiles`, `TestDurableJobRecordsAreBounded` |
| Agent definitions file | 512 KiB | `TestAgentsFileIsLoadedWithASizeLimit` |
| Local sessions | 20 sessions; each 24 messages or 128 KiB; one tool result 32 KiB; one prompt 64 KiB | `TestLocalSessionTrimKeepsTheTaskAndWholeToolGroups`, `TestLocalSessionRejectsAnOversizedPrompt` |
| Local MCP tool input | file 256 KiB, directory 512 KiB, inline text 64 KiB | `TestLocalToolInlineInputsAreBounded` |

Jobs that wait for an approval are not counted by the limit for finished jobs: at most 20 wait, none longer than 24 hours (`TestWaitingJobsAreCappedToTheNewest`, `TestWaitingJobExpiresAfterADay`, `TestTickExpiresAJobThatWaitedAcrossARestart`).

### External MCP servers (`TIINY_EXT_MCP`)

Nothing below is allocated or read while `TIINY_EXT_MCP` is `off` (the default).

| State | Bound | Coverage |
| --- | --- | --- |
| Registry (`external_mcp.json` on flash) | 8 servers, 4 KiB per entry, 16 KiB file; 16 pins per server | `TestExtMCPStoreCaps`, `TestExtMCPStoreLoadDropsBadEntriesByIndex` |
| Token file (`external_mcp_tokens.json`, mode `0600`) | 512 bytes per token, 8338 bytes per file (a largest token for every server); a server is never saved without its token | `TestExtMCPTokenFileFitsEveryServerWithALargestToken`, `TestExtMCPUpsertSavesNothingWhenTheTokenFails`, `TestCLIExtMCPTokenCapMatchesTheBridge` |
| Tool cache | 24 KiB and 32 tools per server (4 list pages, descriptions 512 bytes); refreshed every 60 s for a server that was down at start | `TestExtMCPRegistryCapsArgumentsAndTheCache`, `TestExtMCPRewarmsAServerThatWasDownAtStart` |
| Replies from a server | 128 KiB per reply or event stream, 64 KiB per SSE event | `TestExtMCPClientBoundsReplies`, `TestExtMCPClientRefusesBadReplies` |
| One tool call | arguments 64 KiB; result text handed to the caller 32 KiB; timeout 5 to 660 s per server (default 30) | `TestExtMCPRegistryCapsArgumentsAndTheCache`, `TestExtMCPTimeoutLimitCoversARunnerCommand`, `TestExtMCPClientTimesOut` |
| Calls and fetches at once | 2 calls over all servers, 1 per server; 1 tool-list fetch over all servers | `TestExtMCPRegistryBoundsConcurrentCalls`, `TestExtMCPFetchesOneToolListAtATime` |
| PC runner (on the PC, not in the router build) | config file 16 KiB; one command at a time; output 16 KiB | `TestRunnerConfigFileChecks`, `TestRunnerRunsOneCommandAtATime`, `TestRunnerCommandOutputIsCapped` |

### Telegram

| State | Bound | Coverage |
|---|---:|---|
| Update handlers | 4 at once, plus 2 "busy" answers; polling and webhook share the limit | `TestTelegramPollingAnswersBusyInsteadOfQueueing`, `TestTelegramWebhookSharesTheHandlerCap` |
| One `getUpdates` reply | 10 updates, 1 MiB | `TestTelegramPollingAsksForSmallBatches` |
| Detached jobs (`X-Tiiny-Telegram-Chat-ID`) | 2 at once, one of them in the inference slot; request body 512 KiB; reply 1 MiB, read by the job that holds the slot | `TestAsyncTelegramJobsAreCapped`, `TestAsyncTelegramJobBodyIsBounded`, `TestTelegramAsyncHoldsTheInferenceSlot` |
| Media | photo 2 MiB; audio 8 MiB; speech 8 MiB; generated image 8 MiB; all streamed | `TestTelegramPhotoOverTheLimitIsRefused`, `TestTelegramAudioOverTheLimitIsRefused`, `TestTelegramSpeechOverTheLimitIsRefused` |
| Forwarded content | text document 128 KiB; text handed to the model 32 KiB | `TestForwardedTextDocumentIsCapped`, `TestLimitForwardTextCutsBytesOnARuneBoundary` |
| Device reply kept for a chat answer | 256 KiB; reply of a local command 8 KiB | `TestTelegramDeviceRepliesAreBounded`, `TestTelegramLocalReplyIsBoundedAndNeverPanics` |
| Native import status shown in Telegram | At most 20 entries, keeping the first; source is the 8 KiB local reply, nesting depth at most 8 | `TestTelegramHFImportStatusIsBounded`, `TestTelegramHFImportStatusOmitsPrivateFields` |
| Benchmark results shown in Telegram | At most 20 recent results and 128 bytes per model ID; response excerpts and errors are omitted | `TestTelegramBenchmarkResultsAreBoundedAndOmitReplies` |
| Conversation state | 20 chats | — |
| Confirmation, forward, and dashboard stores | 32, 32, and 32 entries; dashboard state file 16 KiB | `TestTelegramCallbacksForwardsAndDashboard`, `TestTelegramDashboardStateFileIsBounded` |

Uploads continue to stream directly instead of being fully buffered. The stream parser forwards an oversized SSE line fragment-by-fragment; only line fragments up to 32 KiB are retained for usage parsing.

## Go GC tuning on the router

The OpenWrt init script starts the bridge with `GOMEMLIMIT=14MiB` and `GOGC=400`. Both values come from live measurements on the TL-WR1043ND v1 on 2026-12-10.

Why the GC frequency matters here: the stripped MIPS binary is about 10.35 MB, of which about 5.6 MB is code, 2.1 MB pclntab and 1.5 MB read-only data. The router has 24.9 MB of RAM, about 7 MB of it unreclaimable kernel slab, so the page cache cannot hold the whole binary. Every GC cycle walks stacks and type metadata and touches code pages all over the binary; pages that were evicted are read again from the xz squashfs and decompressed in the kernel (about 130 ms per 256 KiB block on this CPU). That kernel time is charged to the bridge process as `stime`. The symptom is `%sys` near 90-100%, `stime` far above `utime`, and `workingset_refault_file` in `/proc/vmstat` growing by thousands per request.

Measured with the same load (10 parallel `GET /health`, then 10 parallel `GET /stats`), each on a freshly restarted bridge, `GOMEMLIMIT=14MiB`:

| GOGC | wall | bridge `stime` | file refaults | RssAnon after |
|---|---|---|---|---|
| 50 | 5 s | 3.67 s | 1,229 pages | 2.4 MB |
| 200 | 1 s | 1.03 s | 178 pages | 1.9 MB |
| 400 | 1 s | 0.13 s | 8 pages | 1.9 MB |

The same load on a bridge that had run for an hour with `GOGC=50` under WebUI polling took 93 s with 68 s of `stime` and 29,834 refaults; one `GET /health` took 55 s. With `GOGC=200` on that same degraded router the load took 3 s.

`GOMEMLIMIT=8MiB` (tried the same day) made it worse still: stime 69,902 ticks against utime 1,012, 93% sys, 0% idle, requests of minutes. The soft limit is the backstop for the heap (normal use needs 1-3.5 MB of anonymous memory), not a tool for keeping the heap small: a smaller heap only means more GC cycles and more code refaults.

Rules: do not set `GOGC` below 200 or `GOMEMLIMIT` below 14 MiB on this router. A change needs a live measurement of `stime`, `%sys` and `workingset_refault_file` under the load above (see docs/tasks/LIVE-CHECKS.md). The request caps (`--max-body-bytes` 1 MiB and `--max-json-values` on the router) bound the heap against the OOM killer. Shrinking the binary's code lowers the refault pressure directly: since the fix/router-load branch the router build leaves out the PC-only CLI, local-mode hook and local PC tools and is built with `-gcflags=-l` for the main package, 9.77 MB stripped instead of 10.35 MB (see the table above). The rest of the size is the runtime and the standard library (net/http, crypto/tls, x509: about 2.5 MB of symbols) and about 1.7 MB of main-package code that the router serves.

The 386 and qemu-mips experiments of the same day ran against fake devices with little live heap and measured GC CPU; they could not show the cost of page refaults on a real 400 MHz core with 24.9 MB of RAM.


### Slow growth until the router stalls (live, 2026-12-23)

The 20-request check above ran on a freshly started bridge and could not show this. Measured on the TL-WR1043ND v1 with the build of 2026-12-19 (9,961,655 bytes), `GOGC=400`, `GOMEMLIMIT=14MiB`, Telegram on without internet, the Tiiny answering `502`, and nobody using the bridge:

| Uptime | RssAnon | RssFile | MemAvailable | file refaults since boot |
|---|---|---|---|---|
| 1 min | 1,988 kB | 5,768 kB | 11.6 MB | 2,193 |
| 11 min | 5,884 kB | 5,688 kB | 6.8 MB | 23,861 |
| 21 min | 8,780 kB | 2,968 kB | 3.8 MB | 24,874 |
| 33 min (stalled) | 9,072 kB | 632 kB | 3.1 MB | 283,490 |

From about 21 minutes on `/health` did not answer within 25 s, and the bridge used 527 s of kernel time in 12 minutes. It did not recover until it was restarted. (The refaults between minutes 8 and 9 came from three SSH sessions opened for the measurement.)

Cause: with `GOGC=400` the heap minimum is 16 MB, so the first collection waits until the heap nears `GOMEMLIMIT`, and the runtime's two-minute forced collection only runs after a first one (`gcTriggerTime` in `runtime/mgc.go` checks `lastgc != 0`). Garbage grew by about 300 kB a minute with no collection at all.

Fix: when a memory limit is set, the bridge hands memory back itself (`go-bridge/heap_release.go`): `debug.FreeOSMemory` runs when a request gives up the inference slot (or a token count ends) with 4 MiB or more held, and every 15 s if the heap grew by 1 MiB since the last collection. `GOGC` and `GOMEMLIMIT` stay as they are. In a memory-limited container, three chats of 878 KB made the next 20 light requests read 0.5 to 1.9 GB of the binary back from disk; releasing after each request brought that down to almost nothing.

Live result with the fix (2026-12-23, binary 9,437,367 bytes, same router and settings, the Tiiny still answering `502`):

| Measure, idle bridge | Before | After |
|---|---|---|
| RssAnon | 2.0 MB rising to 9 MB | 2.7 to 2.9 MB from minute 8 to minute 50 |
| MemAvailable | 11.6 MB falling to 3 MB | 10.6 to 10.8 MB, flat |
| Bridge `stime` | 527 s in 12 minutes while stalled | 3.2 s in 42 minutes |
| File refaults | 258,616 in 12 minutes while stalled | 486 in 42 minutes |

Under load: four chats of 850 kB in a row left RssAnon at 5.3 MB, back at 2.7 MB after 30 s. Twenty light requests (10 `/health`, 10 `/stats` in parallel) took 4.5 s after 50 idle minutes, and 0.2 to 2.5 s when repeated. Not measured: chats that a model answers, because the Tiiny's model service was down.

Rule: a live check of a router release must also watch an idle bridge for at least 40 minutes and record RssAnon, RssFile, MemAvailable and `workingset_refault_file`. RssAnon must level off.

### Live result after the router-load fixes (2026-12-10)

Image without Wi-Fi drivers (`KEEP_WIFI=0`), binary 9.77 MB stripped (PC-only code out, `-gcflags=-l`), `GOGC=400`, `GOMEMLIMIT=14MiB`, fork-free `/router/info`, WebUI refresh two requests at a time:

| Measure | Before (same day) | After |
|---|---|---|
| MemAvailable | 6.0 MB | 11.6 MB |
| Idle 60 s: bridge stime / file refaults | 46 s / 25,000 (scaled from 30 s) | 0.33 s / 78 |
| 20-request load: wall / stime / refaults | 93 s / 68 s / 29,834 | 1 s / 0.74 s / 156 |
| GET /health | 55 s | 0.2 s |
| GET /v1/models | 1 m 44 s - 3 m | 2.4 s (device) |
| GET /router/info | 60 s timeout | 0.26 s |
| MCP tools/list | 18 s cold | 0.04 s |
| chat, Qwen3-4B, 8 tokens | > 5 min | 0.55 s |

## Limitations and owner checks

- No live router RSS, flash usage, thermal behavior, or model-load memory was measured.
- The MIPS artifact verifies build shape and stripped size, but not on-device execution or UPX packaging.
- A five-client live router profile requires owner hardware and remains outside this fake-only local run.
