# Router resource budget

## Scope

These measurements were collected on 2026-12-09 in the repository's Go 1.22 Alpine verification container. They use local fake upstreams and do not contact Tiiny hardware, OpenWebUI, Telegram, HuggingFace, or any external service.

The RSS numbers cover the Go test process containing the bridge and fake HTTP server. They are repeatable development-host measurements, not on-device TL-WR1043ND measurements. Production NPU inference remains serialized by `npuSem`; the budget test temporarily allows five concurrent in-process slots so that five streaming requests overlap.

## Measured results

| Item | Result |
|---|---:|
| Stripped Linux MIPS soft-float binary | 9,044,151 bytes (8.63 MiB) |
| Idle RSS with bridge and fake upstream ready | 8,212 KiB (8.02 MiB) |
| RSS with five active fake SSE streams | 12,116 KiB (11.83 MiB) |
| RSS increase during the five-stream load | 3,904 KiB (3.81 MiB) |
| Goroutines before load | 3 |
| Goroutines while five streams are active | 28 |
| Goroutines after stream completion and cleanup | 3 |

The fake streams each emit 128 SSE data events before waiting for a shared release. The active-load measurement is taken only after all five streams have reached the upstream and flushed data.

## Reproduction

MIPS binary:

```sh
podman run --rm --no-hosts \
  -v "$PWD:/src:Z" -w /src/go-bridge docker.io/library/golang:1.22-alpine \
  sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat \
    go build -ldflags="-s -w" -o /tmp/tiiny-bridge-mips . &&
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

| State | Bound | Coverage |
|---|---:|---|
| Non-upload request bodies | 4 MiB through `http.MaxBytesReader` | upload and auth tests |
| SSE/NDJSON parser line fragments | 32 KiB | `TestProxyStreamLongLineUsesBoundedReader` |
| Ephemeral client tokens | 256 live entries; oldest expiry evicted | `TestEphemeralTokenStoreIsBounded` |
| Auth failure entries | 256; oldest entry evicted | `TestAuthFailureLimiterIsBounded` |
| Log ring buffer | 250 lines / 128 KiB | `TestRingLogBufferTrimsAndNotifies` |
| Audit records | 100 | `TestLogAndAuditHandlersUseBoundedState` |
| Route counters | 200 unique route/status keys | `TestLogMetricsAndDisconnectStateRemainBounded` |
| Per-client usage counters | 256 client entries, including cloud counters | `TestCloudBudgetStatsAndAlerts` |
| Telegram conversation state | 20 chats | existing Telegram tests |
| Telegram confirmation, forward, and dashboard stores | 32, 32, and 32 entries | `TestTelegramCallbacksForwardsAndDashboard` |
| Presets, webhooks, and active batch jobs | 32, 16, and 10 | existing automation tests |

Uploads continue to stream directly instead of being fully buffered. The stream parser forwards an oversized SSE line fragment-by-fragment; only line fragments up to 32 KiB are retained for usage parsing.

## Limitations and owner checks

- No live router RSS, flash usage, thermal behavior, or model-load memory was measured.
- The MIPS artifact verifies build shape and stripped size, but not on-device execution or UPX packaging.
- A five-client live router profile requires owner hardware and remains outside this fake-only local run.
