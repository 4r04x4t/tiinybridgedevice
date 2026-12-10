# Implementation Status (One Row Per ID)

Status values: `todo`, `in-progress`, `done`, `blocked`, `needs-owner`, `needs-hardware`.

| ID | Title | Source | Status | Commit(s) | Tests | Live check needed | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P1 | Universal `hf.co/` routing on `/v1` | `EXTENSION-PROPOSAL.md#P1` | done | `0e7d88e` | `TestHFRoutingAuthAndGuardrails` | Live `hf.co/` stream | Table-driven `resolveInferenceTarget` |
| P2 | Auto-start `wa-openwebui` on demand | `EXTENSION-PROPOSAL.md#P2` | done | `0e7d88e` | `TestRouterHFOllamaFallback` | Stopped `wa-openwebui` | Single-flight + 30s up cache |
| P3 | Memory-fit preflight for GGUF pulls | `EXTENSION-PROPOSAL.md#P3` | done | `0e7d88e` | `TestHFResolveOracleAndSSRF`, `TestRouterHFOllamaPullURLMemoryPreflight` | Oversize pull | HEAD content-length gate + `--ollama-max-model-gb` |
| P3b | Sharded GGUF support | `EXTENSION-PROPOSAL.md#P3b` | blocked | `0e7d88e`, `3480faa` | `TestHFResolveOracleAndSSRF`, `TestHFShardedReportsGroupsWithoutAPublishedSize`, `TestRouterHFOllamaPullURLIsHonestlyNotImplemented`, `TestCLIHFUploadFailsImmediately` | Live merge + upload | `scripts/gguf-merge-import.sh` (POSIX shell). Blocked 2026-12-10: the upload step was removed (`pull-url` answers 501, `hf-upload` is disabled, the OpenWebUI port is private), so a merged GGUF file cannot be imported through the bridge; the script only merges |
| P4 | Upstream quirk adapters | `EXTENSION-PROPOSAL.md#P4` | done | `0e7d88e` | `TestMultipartASRAutoLoadAndHelperResponses` | Live Base TTS & ASR | `isBaseTTSModel` + 4KB multipart peek |
| P5 | WebUI HF & video additions | `EXTENSION-PROPOSAL.md#P5` | done | `0909213` | Manual / JS | Open WebUI HF panel | Delegated listeners + `esc()` |
| P6 | Router robustness (WR1043ND) | `EXTENSION-PROPOSAL.md#P6` | done | `0e7d88e` | `go test ./...` | Flash + `/tmp` check | `GOMEMLIMIT=14MiB`, offline errors |
| P7 | Unified model catalog `/v1/models` | `EXTENSION-PROPOSAL.md#P7` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live NPU + Ollama | `owned_by` + 10s cache |
| P8 | Fallback routing chain | `EXTENSION-PROPOSAL.md#P8` | done | `b98d448`, `8440b54` | `TestFallbackChainRetriesOnce`, `TestOpenCircuitUsesFallbackModel` | Live `529` fallback | One fallback before response bytes; O3 degraded fallback included |
| P9 | Per-client quotas & rate limits | `EXTENSION-PROPOSAL.md#P9` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | — | `--client-tokens` `:rpm=N:tpd=N`, `429` |
| P10 | Observability (`/metrics`, SSE logs) | `EXTENSION-PROPOSAL.md#P10` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/metrics` scrape | Prometheus text + SSE `/router/logs/stream` |
| P11 | Health alerts to Telegram | `EXTENSION-PROPOSAL.md#P11` | needs-hardware | `20c67aa`, `7ca6698` | `TestHealthRegistryRepairBudgetAndFailureTransitions`, `TestAuthLockoutAlertUsesAllowedChats` | Live Telegram alert | Requires live Telegram bot token. Implemented (`alertComponentIncident` sends one message per incident through `sendBridgeAlert`); live check open. The Telegram delivery of a health incident has no direct test |
| P12 | Request queue with visibility | `EXTENSION-PROPOSAL.md#P12` | needs-hardware | `0e7d88e`, `b91c8e5`, `70fc39a` | `TestAgentModelCallQueuesForTheInferenceSlot`, `TestInferenceSlotIsNotGivenToACancelledCaller`, `TestResponsesViaChatQueueWaitCancelled` | Live concurrent load | NPU mutex queue active; FIFO depth pending. Implemented as a one-slot queue (`acquireInferenceSlot`) with `npu_busy` on `/health`; no queue depth is reported; live check open |
| P13 | Rerank and RAG helpers | `EXTENSION-PROPOSAL.md#P13` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live embeddings rerank | `POST /v1/rerank` cosine similarity |
| P14 | MCP expansion | `EXTENSION-PROPOSAL.md#P14` | done | `0e7d88e` | `TestRemoteCLICommands` | Live MCP client | Includes `tiiny_model_test` |
| P15 | Config backup and restore | `EXTENSION-PROPOSAL.md#P15` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Reflash restore test | `GET /router/config/export`, `POST /router/config/import` |
| P16 | Compatibility test suite | `EXTENSION-PROPOSAL.md#P16` | needs-hardware | — | `test_bridge.sh` | Live `test_bridge.sh` | Unit tests pass; live device matrix pending |
| W1 | WebUI navigation & tabs | `EXTENSION-PROPOSAL.md#W1` | done | `0909213` | Manual | Open WebUI tabs | Tabbed UI |
| W2 | Dashboard home & sparklines | `EXTENSION-PROPOSAL.md#W2` | todo | — | — | Live `/stats` sparkline | Live router telemetry check pending. Corrected 2026-12-10: no sparkline code exists in `webui.html`, so there is nothing to check live yet |
| W3 | Playground upgrade | `EXTENSION-PROPOSAL.md#W3` | needs-hardware | — | — | Live chat compare | Live multi-model playground check pending |
| W4 | Model manager unified table | `EXTENSION-PROPOSAL.md#W4` | done | `0909213` | Manual | Live Model Lab | Model Lab + HF Ollama list |
| W5 | Live logs SSE viewer | `EXTENSION-PROPOSAL.md#W5` | done | `0909213` | Manual | Live SSE tail | `EventSource` `/router/logs/stream` |
| W6 | Usability & accessibility | `EXTENSION-PROPOSAL.md#W6` | done | `0909213` | Manual | Keyboard nav check | Focus-visible, reduced-motion, ARIA |
| W7 | PWA / mobile manifest & SW | `EXTENSION-PROPOSAL.md#W7` | in-progress | `f788498` | `TestResearchFIMAndPWA` | Install on phone | `/manifest.json` + `/sw.js`. Corrected 2026-12-10: both files are served and the page links the manifest, but no script registers the service worker |
| W8 | Onboarding wizard | `EXTENSION-PROPOSAL.md#W8` | todo | — | — | Fresh boot wizard | Requires fresh WR1043ND flash without token. Corrected 2026-12-10: no onboarding wizard code exists (no match for `wizard` or `onboard` in `go-bridge/`) |
| T0a | UTF-16-safe Telegram split | `EXTENSION-PROPOSAL.md#T0a` | done | `0e7d88e` | `TestTelegramUTF8Split` | — | `utf16RuneUnits` + emoji test |
| T0b | Base TTS `voice` fix | `EXTENSION-PROPOSAL.md#T0b` | done | `0e7d88e` | `go test ./...` | Live Base TTS | `isBaseTTSModel` |
| T0c | Destructive command confirm | `EXTENSION-PROPOSAL.md#T0c` | done | `0e7d88e` | `go test ./...` | Live Telegram button | `tgRequestConfirm` |
| T0d | No secrets in `tgcloud-bot` | `EXTENSION-PROPOSAL.md#T0d` | done | `341c2f6`, `5fa3d8c` | `preflight-secrets.sh` | — | Placeholders only + `kv` storage |
| T1 | Inline keyboards & callbacks | `EXTENSION-PROPOSAL.md#T1` | done | `0e7d88e` | `go test ./...` | Live `/menu` tap | `/menu` + `callback_query` |
| T2 | Telegram streaming edits | `EXTENSION-PROPOSAL.md#T2` | in-progress | `f788498` | `TestTelegramCallbacksForwardsAndDashboard` | Live Telegram edit | `tgSendTyping` + `tgEditMessage`. Corrected 2026-12-10: `tgEditMessage` and `tgSendTyping` are called only by that test; no reply path uses them, so replies are not streamed by editing a message |
| T3 | Per-chat conversation memory | `EXTENSION-PROPOSAL.md#T3` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | Live multi-turn chat | `/new`, `/system`, `/model`, `/regenerate` |
| T4 | Telegram formatting | `EXTENSION-PROPOSAL.md#T4` | todo | — | — | Live MarkdownV2 | Requires live Telegram API parse check. Corrected 2026-12-10: replies are sent as plain text; no `parse_mode` or MarkdownV2 code exists |
| T5 | Media inputs/outputs | `EXTENSION-PROPOSAL.md#T5` | done | `0e7d88e` | `go test ./...` | Live photo/voice | Photo OCR + Voice ASR + `/img` + `/tts` |
| T6 | `setMyCommands` at startup | `EXTENSION-PROPOSAL.md#T6` | done | `f788498` | `go test ./...` | Live `/` menu | `tgSetMyCommands` called on bot boot |
| T7 | Proactive alerts & schedules | `EXTENSION-PROPOSAL.md#T7` | needs-hardware | `20c67aa`, `7ca6698` | Same as `P11`, `TestCloudBudgetStatsAndAlerts` | Live alert | Requires live Telegram bot token. Alerts implemented (health incidents, auth lockout, cloud budget); live check open. No code for scheduled messages was found |
| T8 | Telegram role tiers | `EXTENSION-PROPOSAL.md#T8` | needs-hardware | `4c0024f` | `TestTelegramAdminCommandsNeedAnAdmin`, `TestTelegramUserCommandsStayOpenToAllowedUsers`, `TestTelegramAdminRules` | Live multi-user test | Admin tier implemented (`TELEGRAM_ADMIN_USERS`, private-chat rule); the live check with several Telegram user IDs is still open |
| T9 | Telegram modular structure | `EXTENSION-PROPOSAL.md#T9` | done | `0e7d88e` | `go test ./...` | — | Split into `telegram_ext.go` |
| S1 | Bridge command forwarder | `EXTENSION-PROPOSAL.md#S1` | done | `0e7d88e`, `341c2f6` | `TestPresetsWebhooksBatchAndTelegramParity` | Live `tgcloud` call | `POST /router/telegram/command` |
| SV1 | `tgcloud` secrets in `kv` (`/setup`) | `EXTENSION-PROPOSAL-VISION.md#SV1` | done | `5fa3d8c` | `node --check` | `npx tgcloud run` | `kv_secrets.js` + `/setup` `deleteMessage` |
| SV2 | `tgcloud` external health watchdog | `EXTENSION-PROPOSAL-VISION.md#SV2` | done | `5fa3d8c` | `node --check` | `npx tgcloud tasks` | `bridge_health.js` cron + alert/recovery |
| SV3 | `tgcloud` dedupe/retries/offline queue | `EXTENSION-PROPOSAL-VISION.md#SV3` | done | `f788498`, `511d5f0` | `node --check`, tgcloud Node tests | `npx tgcloud run` | `kv` dedupe, 4-step backoff, pending SQLite queue |
| SV4 | `tgcloud` callbacks & inline mode | `EXTENSION-PROPOSAL-VISION.md#SV4` | done | `f788498`, `bf1a6dc` | `node --check`, tgcloud Node tests | `npx tgcloud run` | Callback forwarding + approval `kv` + inline queries |
| SV5 | `tgcloud` static Mini App | `EXTENSION-PROPOSAL-VISION.md#SV5` | done | `28edc61` | `tgcloud-bot/tgcloud/tests/sv5.test.mjs` (`whitelist is default deny and accepts configured or database IDs`, `message splitting preserves surrogate pairs`, `model command parser is allowlisted`, `serverless approval callbacks are bounded and parsed`) | `npx tgcloud push` | Static `dist/` Dashboard/Chat/Models/Approvals. Corrected 2026-12-10: no Playwright test is in the repository |
| SV6 | `tgcloud` SQLite schema | `EXTENSION-PROPOSAL-VISION.md#SV6` | done | `341c2f6`, `9ecdf85` | — | `npx tgcloud migrate --dry-run` | Settings/history/usage/alerts/pending tables. Corrected 2026-12-10: only a `node --check` syntax check was run; no test in the repository covers the schema |
| SV7 | `tgcloud` deploy & CI | `EXTENSION-PROPOSAL-VISION.md#SV7` | needs-owner | — | — | `npx tgcloud push` | Needs owner `TGCLOUD_TOKEN` |
| N1 | Secure-by-default non-loopback auth | `EXTENSION-PROPOSAL.md#N1` | done | `c51f843` | `TestPreLANBlockers` | LAN `401` check | Refuses open non-loopback start |
| N2 | Scoped client/admin tokens | `EXTENSION-PROPOSAL.md#N2` | done | `c51f843` | `TestPreLANBlockers` | LAN `401` check | Admin token required on `/router/*` |
| N3 | Constant-time token compare | `EXTENSION-PROPOSAL.md#N3` | done | `94bbb13` | `go test ./...` | — | `subtle.ConstantTimeCompare` |
| N4 | Brute-force lockout | `EXTENSION-PROPOSAL.md#N4` | done | `94bbb13`, `90b5917` | `TestAuthFailureLimiterBackoffLockoutAndExpiry` | — | Bounded IP map, 10-failure backoff, 50-failure lockout |
| N5 | Admin LAN/RFC1918 exposure guard | `EXTENSION-PROPOSAL.md#N5` | done | `c51f843` | `TestPreLANBlockers` | WAN `403` check | `isLANOrLoopback` |
| N6 | HTTP security headers (CSP) | `EXTENSION-PROPOSAL.md#N6` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Browser console check | `applySecurityHeaders` |
| N7 | Auto self-signed TLS | `EXTENSION-PROPOSAL.md#N7` | done | `0e7d88e` | `TestDynDNSAndSelfSignedCert` | Live HTTPS check | `--tls-auto` |
| N8 | Audit ring buffer | `EXTENSION-PROPOSAL.md#N8` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/router/audit` | `auditSnapshot` |
| N9 | WireGuard peer QR & download-once | `EXTENSION-PROPOSAL.md#N9` | done | `0e7d88e`, `0909213` | `TestEncodeQRSvg`, `TestWireGuardAddPeerValidation` | Live `zbarimg` scan | Explicit click QR + `qr.go`; validated peer CIDR/key/name |
| N11 | Reachability self-test | `EXTENSION-PROPOSAL.md#N11` | done | `eec9c70` | `TestRemoteCLICommands` | Live `/router/selftest` | `cli doctor` + `/router/selftest` |
| B1 | WebUI `esc()` + XSS delegation | `EXTENSION-PROPOSAL.md#B1` | done | `0909213` | Manual browser check | Live XSS model name | `esc()`, `textContent`, `data-*` |
| B2 | `hf.co/` OpenWebUI auth injection | `EXTENSION-PROPOSAL.md#B2` | done | `0e7d88e` | `TestHFRoutingAuthAndGuardrails` | Live `hf.co/` chat | `applyTargetAuth` |
| B3 | Unified `resolveInferenceTarget` | `EXTENSION-PROPOSAL.md#B3` | done | `0e7d88e` | `TestHFRoutingAuthAndGuardrails` | Live `hf.co/` chat | Prefix table + `--ollama-port` |
| B4 | Single-flight OpenWebUI start | `EXTENSION-PROPOSAL.md#B4` | done | `0e7d88e` | `TestRouterHFOllamaFallback` | Live stopped webapp | 3s probe + 30s cache + backoff |
| B5 | Async streaming Telegram `/hf_pull` | `EXTENSION-PROPOSAL.md#B5` | done | `0e7d88e` | `go test ./...` | Live `/hf_pull` | `tgPullHFOllamaAsync` |
| B6 | Redact secrets in Telegram configs | `EXTENSION-PROPOSAL.md#B6` | done | `0e7d88e` | `go test ./...` | Live `/client_config` | `redactTelegramSecrets` |
| B7 | Strict `isBaseTTSModel` detection | `EXTENSION-PROPOSAL.md#B7` | done | `0e7d88e` | `go test ./...` | Live Base TTS | `-Base` / `_Base` suffix |
| B8 | Telegram UTF-16 split + emoji test | `EXTENSION-PROPOSAL.md#B8` | done | `0e7d88e` | `TestTelegramUTF8Split` | — | `utf16RuneUnits` |
| B9 | QR edge cases + click-to-show | `EXTENSION-PROPOSAL.md#B9` | done | `0e7d88e`, `0909213` | `TestEncodeQRSvg` | Live `zbarimg` scan | `qr_error` + explicit click |
| B10 | CLI dispatch before `newBridge` | `EXTENSION-PROPOSAL.md#B10` | done | `0e7d88e` | `TestRemoteCLICommands` | Live `--cli` | `--token-file` + command table |
| B11 | Unified `/v1` client-config URL | `EXTENSION-PROPOSAL.md#B11` | done | `0e7d88e` | `TestRouterClientConfig` | Live Codex CLI | Emits `/v1` for all models |
| B12 | `pullSem` for `/router/hf/ollama/pull` | `EXTENSION-PROPOSAL.md#B12` | done | `0e7d88e` | `go test ./...` | — | `isLongRunningAdminRoute` |
| B13 | `errors.Is`/`As` disconnect stats | `EXTENSION-PROPOSAL.md#B13` | done | `0e7d88e` | `TestClassifyDisconnectReason` | — | Exposed in `/stats` |
| B14 | `tiiny-desktop` `127.0.0.1` + `setcap` | `EXTENSION-PROPOSAL.md#B14` | done | `0e7d88e` | `go test ./...` | Live Tiiny Desktop | No `0.0.0.0` or `sudo` |
| D1 | Project info & `/router/about` | `EXTENSION-PROPOSAL.md#D1` | done | `0e7d88e`, `0909213` | `TestDonationAddressesMatchREADME` | Live Support modal | Single source of truth `project_info.go` |
| D2 | License & repo metadata | `EXTENSION-PROPOSAL.md#D2` | needs-owner | — | — | — | Owner must choose `LICENSE` |
| G-BLOCK-1 | Refuse open non-loopback start | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `c51f843` | `sh -n tiiny-bridge.openwrt` | Boot without token | Loopback default in `tiiny-bridge.openwrt` |
| G-BLOCK-2 | Remove `/tmp/tiiny-bridge` override | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `c51f843` | `sh -n tiiny-bridge.openwrt` | — | Uses `/usr/bin/tiiny-bridge` |
| G-BLOCK-3 | Move secrets to `0600` `secrets.env` | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `c51f843` | `go test ./...` | Router `/etc/tiiny-bridge/secrets.env` | `persistSecretsEnvFile` |
| G-BLOCK-4 | LAN-only admin & admin token | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `c51f843` | `TestPreLANBlockers` | WAN `403` check | `isLANOrLoopback` |
| G-BLOCK-5 | Constant-time, `MaxBytesReader`, timeouts | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `94bbb13` | `go test ./...` | — | `IdleTimeout`, `MaxHeaderBytes` |
| G-BLOCK-6 | TiinyOS relay `127.0.0.1` default | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `90a791b` | `go test ./...` | `netstat -lnp` | Disabled by default; `127.0.0.1` bind |
| G-BLOCK-7 | Firewall `scripts/preflight.sh` | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `dc0a04a` | `sh -n scripts/preflight.sh` | Run on WR1043ND | Read-only WAN check |
| G-BLOCK-8 | Zero Python across repo/scripts | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `3480faa` | `scripts/verify.sh` | — | Pure POSIX shell + Go |
| G-AUTO-1 | Unlimited `procd` respawn retries | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `a0c8dfb` | `sh -n tiiny-bridge.openwrt` | Crash respawn test | `respawn 3600 5 0` |
| G-AUTO-2 | Clock sync before DynDNS/TLS | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `a360b01`, `69a6e34` | `go test ./...` | Cold boot offline | `syncClockFromDevice` + `NsecToTimeval` |
| G-AUTO-3 | Boot wait + gated Telegram start | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `536afa6` | `go test ./...` | Cold boot with Tiiny | `waitForDeviceBoot` |
| G-AUTO-10 | Extended `/health` & `cli doctor` | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `eec9c70` | `TestRemoteCLICommands` | Live `/health` | `clock_sane`, `openwebui_up`, `free_ram_kb`, `last_error` |
| G-AUTO-4 | 24h router soak test | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | 24h soak on router | Requires WR1043ND hardware |
| G-AUTO-5 | AC power-loss recovery | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | Unplug/replug test | Requires WR1043ND + Tiiny hardware |
| G-AUTO-6 | USB re-plug hotplug recovery | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | Unplug/replug `usb0` | Requires WR1043ND + Tiiny hardware |
| G-AUTO-7 | Watchdog auto-heal on freeze | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `0e7d88e` | `go test ./...` | Live freeze test | `watchdog.go` pin & failover |
| G-AUTO-8 | Safe sysupgrade config preserve | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | Live sysupgrade | `/etc/tiiny-bridge/` preserved |
| G-AUTO-9 | Flash wear / log size cap | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | Bounded ring buffers in RAM |
| G-AUTO-11 | Remote log bundle download | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `GET /router/logs/report` |
| G-AUTO-12 | Safe rollback on bad config | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | Live rollback | `scripts/router-restore.sh` |
| G-TEST | Pre-LAN hardware checklist | `EXTENSION-PROPOSAL-VISION.md#G-TEST` | needs-hardware | — | — | Live G-TEST on router | Owner runs pre-LAN checks on WR1043ND |
| K1 | Remove exploit material from tree | `EXTENSION-PROPOSAL-VISION.md#K1` | needs-owner | `50fbd3e`, `f5d7dd5`, `0049efa` | `preflight-secrets.sh --tree` | Owner history scrub | Tree clean; git history cleanup remains owner work |
| K2 | Secret & exploit scanner + `.gitignore` | `EXTENSION-PROPOSAL-VISION.md#K2` | done | `ccbc2ef` | `preflight-secrets.sh --tree` | — | `scripts/preflight-secrets.sh` |
| K3 | Placeholder-only config test | `EXTENSION-PROPOSAL-VISION.md#K3` | done | `9779363` | `TestExampleConfigsContainNoLiveSecrets` | — | Asserts no live secrets in configs |
| K4 | `SECURITY.md` + Security changelog | `EXTENSION-PROPOSAL-VISION.md#K4` | done | `cbf45d9` | — | — | `SECURITY.md` |
| H-WIDE-1 | HF compatibility oracle | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-1` | done | `0e7d88e` | `TestHFResolveOracleAndSSRF` | Live `/router/hf/resolve` | Format/quant/RAM-fit verdict |
| H-WIDE-2 | Toolkit-aware native matcher | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-2` | done | `0e7d88e` | `go test ./...` | Live `/router/hf/compatible` | 6-toolkit base map |
| H-WIDE-3 | Sharded GGUF merge + register | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-3` | blocked | `0e7d88e`, `3480faa` | `TestHFResolveOracleAndSSRF`, `TestHFShardedReportsGroupsWithoutAPublishedSize`, `TestRouterHFOllamaPullURLIsHonestlyNotImplemented`, `TestCLIHFUploadFailsImmediately` | Live `gguf-merge-import.sh` | `/router/hf/ollama/sharded`. Blocked 2026-12-10: the endpoint only reports the shard groups; the upload step was removed (see `P3b`), so a merged GGUF file cannot be registered through the bridge |
| H-WIDE-4 | Safetensors -> GGUF converter | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-4` | blocked | — | — | — | Blocked by `AGENTS.md` invariant 11 (requires Python `convert_hf_to_gguf.py`) |
| H-WIDE-5 | Direct upload & SSRF-safe `pull-url` | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-5` | done | `0e7d88e`, `61b81de` | `TestSSRFProtectionAndRedirects`, `TestRouterHFOllamaPullURLMemoryPreflight` | Live `pull-url` | DNS/redirect checks + bounded GGUF preflight |
| H-WIDE-7 | Unified model library | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-7` | done | `0e7d88e` | `go test ./...` | Live `/router/models/library` | NPU + Ollama + RAM-fit |
| L1 | Structured, levelled logging | `EXTENSION-PROPOSAL-VISION.md#L1` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `--log-level`, `logEvent` |
| L2 | Filtered query & SSE log stream | `EXTENSION-PROPOSAL-VISION.md#L2` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live SSE tail | `/router/logs/stream` + 128 KB cap |
| L4 | Prometheus metrics `/metrics` | `EXTENSION-PROPOSAL-VISION.md#L4` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/metrics` scrape | Requests/tokens/disconnects |
| L5 | Audit ring buffer `/router/audit` | `EXTENSION-PROPOSAL-VISION.md#L5` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | Bounded 100-entry ring |
| L6 | Request ID correlation | `EXTENSION-PROPOSAL-VISION.md#L6` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `X-Tiiny-Request-Id` |
| L7 | Diagnostic report bundle | `EXTENSION-PROPOSAL-VISION.md#L7` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `GET /router/logs/report` |
| L8 | WebUI SSE log viewer & CLI `--follow` | `EXTENSION-PROPOSAL-VISION.md#L8` | done | `0e7d88e`, `0909213` | `go test ./...` | Live browser SSE | `EventSource` + `cli logs --follow` |
| M1 | Model test suite definitions | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0e7d88e` | `TestModelTestSequentialRunner` | Live multi-model run | `builtinTestSuites` in `modeltest.go` |
| M2 | Sequential model test runner | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0e7d88e` | `TestModelTestSequentialRunner` | Live multi-model run | `POST /router/modeltest` |
| M3 | Model Lab WebUI tab | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0909213` | Manual | Live Model Lab | Model Lab table in `webui.html` |
| M4 | Regression baseline compare | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `8151f7a` | `TestModelTestRegressionReportsNewFailures`, `TestModelTestLeaderboardHTTPFormat` | — | Leaderboard, JSON/CSV/Markdown, rerun + regression diff |
| M5 | Markdown benchmark export | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0e7d88e` | `TestModelTestSequentialRunner` | — | `GET /router/modeltest/<id>?format=md` |
| M6 | Telegram `/modeltest` command | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0e7d88e` | `go test ./...` | Live `/modeltest` | Telegram runner trigger |
| V2 | Webhooks & JSONL Batch API | `EXTENSION-PROPOSAL-VISION.md#V2` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` (preset, webhook delivery, batch) | Live `/v1/batch` | `automation.go` |
| V3 | Prompt presets library | `EXTENSION-PROPOSAL-VISION.md#V3` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | — | `/router/presets` |
| F1 | Dual NPU+CPU `--compute-plan` | `EXTENSION-PROPOSAL-VISION.md#F1` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live dual compute | `applyComputePlan` |
| F2 | Cross-modality pipelines | `EXTENSION-PROPOSAL-VISION.md#F2` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live `/router/pipelines` | `pipelines.go` |
| F3 | Vault KB RAG everywhere | `EXTENSION-PROPOSAL-VISION.md#F3` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live Vault RAG | `X-Tiiny-RAG: vault` / `rag: true` |
| F9 | Home network AI profiles | `EXTENSION-PROPOSAL-VISION.md#F9` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | `home-assistant`, `obsidian`, `continue`, `zed`, `aider` |
| Part I | Pastel Night WebUI theme | `EXTENSION-PROPOSAL-VISION.md#Part I` | done | `0909213` | Manual | Check 375px + desktop | Pre-paint `localStorage`, WCAG AA |
| J1 | Kali / BlackArch client profiles | `EXTENSION-PROPOSAL-VISION.md#J1` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | `kali` / `blackarch` profiles |
| J2 | `security_audit` defensive preset | `EXTENSION-PROPOSAL-VISION.md#J2` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | Defensive tool-output analysis preset |
| J3 | Defensive-only audit guardrails | `EXTENSION-PROPOSAL-VISION.md#J3` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | Refuses offensive exploit generation |
| J4 | Engagement Vault KB isolation | `EXTENSION-PROPOSAL-VISION.md#J4` | needs-owner | — | — | — | Tiiny Vault upload/query namespace contract is not exposed in this branch; owner must define tenant/collection semantics |
| L-TG-1 | Telegram 2FA approvals | `EXTENSION-PROPOSAL-VISION.md#L-TG-1` | done | `0e7d88e` | `go test ./...` | Live tap Confirm | Reboot, shutdown, unload_all, power off, wifi off |
| L-TG-2 | Pinned live status message | `EXTENSION-PROPOSAL-VISION.md#L-TG-2` | done | `d814c98` | `TestTelegramDashboardIsPinnedAndEditedOnlyOnChange` | Live pinned message | Change-aware pin/edit loop + buttons |
| WF1 | Fix router Wi-Fi `uci` rollback | `EXTENSION-PROPOSAL-VISION.md#WF1` | done | `0e7d88e` | `go test ./...` | Live `KEEP_WIFI=1` router | `runUCISteps` + `uci revert wireless` |
| WF2 | Delete `/wifi_connect` password msg | `EXTENSION-PROPOSAL-VISION.md#WF2` | done | `0e7d88e` | `go test ./...` | Live `deleteMessage` | `tgHandleWifiConnect` |
| WF3 | Router AP SSID/channel/client mgmt | `EXTENSION-PROPOSAL-VISION.md#WF3` | todo | — | — | Live `KEEP_WIFI=1` router | Requires OpenWrt Wi-Fi hardware. Corrected 2026-12-10: `/router/wifi` only reports and switches the radio; no SSID, channel or client management code exists |
| WF5 | USB ↔ Wi-Fi failover hysteresis | `EXTENSION-PROPOSAL-VISION.md#WF5` | done | `0e7d88e` | `TestTransportFailoverHysteresis` | Live USB unplug | 3-fail / 5-ok + 60s dwell + `/router/transport` |
| WF6 | Typed Tiiny Wi-Fi management | `EXTENSION-PROPOSAL-VISION.md#WF6` | needs-hardware | — | — | Live Tiiny Wi-Fi scan | Requires live `wifi.api.tiiny` |
| O1 | `goSafe` + HTTP panic recovery | `EXTENSION-PROPOSAL-VISION.md#O1` | done | `1fd82fa`, `a9702c0` | `TestGoSafeRestartsPanickedLoop`, `TestHTTPPanicReturnsNormalizedError` | — | All goroutines routed via `goSafe` |
| O2 | Remove client-cred login + health repair registry | `EXTENSION-PROPOSAL-VISION.md#O2` | done | `ebadcc1`, `20c67aa` | `TestProxyRefreshesTiinyAuthWithoutUsingClientCredential`, `TestHealthRegistryEnforcesRepairBudget` | Live `401` refresh | Cooldown refresh + bounded component repairs |
| O3 | Upstream circuit breakers | `EXTENSION-PROPOSAL-VISION.md#O3` | done | `af966d2` | `TestCircuitBreakerOpensAndHalfOpensOneProbe`, `TestOpenCircuitUsesFallbackModel` | — | Five failures, 30s half-open, degraded P8 fallback |
| O4 | Atomic bridge-state persistence | `EXTENSION-PROPOSAL-VISION.md#O4` | done | `1fd82fa`, `dabbb3f` | `TestPrivateStateFilesAreAtomicAndSecretSafe` | — | Atomic private `0600`, no `/tmp` fallback |
| O5 | Crash forensics log | `EXTENSION-PROPOSAL-VISION.md#O5` | done | `1fd82fa`, `dabbb3f` | `TestPrivateStateFilesAreAtomicAndSecretSafe` | — | Private crash file omits panic values |
| P-DEV | `verify.sh`, CI, quality gate & budget | `EXTENSION-PROPOSAL-VISION.md#P-DEV` | done | `b98d448` | `scripts/verify.sh`, `TestRouterBudgetWithFiveConcurrentStreams`, Go coverage >=65% | Live router RSS | `verify.sh`, no-Python CI/preflight, `docs/tasks/BUDGET.md` |
| Q1 | Smart routing `tiiny-auto` | `EXTENSION-PROPOSAL-VISION.md#Q1` | done | `b4c8582`, `9a3f2ce` | `TestQ1SmartRoutingAndHeader` | Live `tiiny-auto` | Configurable vision model + tools/length routing + `local:<model>` served-by |
| Q4 / X-JSON | `json_schema` validation & repair | `EXTENSION-PROPOSAL-VISION.md#Q4` | done | `5af4484` | `TestStructuredOutputRetriesOnce`, `TestStructuredOutputFailsClosedAfterRepair` | — | Recursive schema validation + one repair retry |
| X-FIM | `/v1/fim/completions` endpoint | `EXTENSION-PROPOSAL-VISION.md#Q7` | done | `f788498` | `TestResearchFIMAndPWA` | Live FIM | `handleFIMCompletions` |
| R1 | Block `/webapp/9891/*` (`403`) | `EXTENSION-PROPOSAL-VISION.md#R1` | done | `d9a81c0` | `TestOpenWebUIPrivateAndCredRotation` | Live `:9891` `403` | `openwebui_private` |
| R2 | Bridge-owned OpenWebUI cred rotation | `EXTENSION-PROPOSAL-VISION.md#R2` | done | `d9a81c0`, `32479e1`, `573c41c` | `TestOpenWebUIRotationRejectRestoresBootstrapCredential` | Live bootstrap rotation | Definite rejection rolls back; network ambiguity preserves new cred |
| R3 | OpenWebUI `ENABLE_SIGNUP=false` | `EXTENSION-PROPOSAL-VISION.md#R3` | done | `d9a81c0` | `TestOpenWebUIPrivateAndCredRotation` | Live admin config | `enforceOpenWebUILockdown` |
| R4 | Tiiny USB `/30` isolation check | `EXTENSION-PROPOSAL-VISION.md#R4` | done | `d9a81c0` | `sh -n scripts/preflight.sh` | Run `preflight.sh` | Documented in `preflight.sh` |
| R5 | `openwebui_auth_ok` in `/health` | `EXTENSION-PROPOSAL-VISION.md#R5` | done | `d9a81c0` | `go test ./...` | Live `/health` | Exposed in `/health` |
| R-RES | Deep research `/router/research` | `EXTENSION-PROPOSAL.md#R1` | done | `f788498` | `TestResearchFIMAndPWA` | Live `/router/research` | `research.go` + `/research` |
| T-AG-4 | MCP tools that save main-model tokens | `EXTENSION-PROPOSAL-VISION.md#T-AG-4` | done | `e213d3a` | `TestMCPLocalTokenSavingTools` | Live Claude Code `--mcp-stdio` | `local_*` tools, root allowlist, `CLAUDE.md` & `.claude/agents/local-reader.md` |
| T-AG-1 | Real Anthropic Messages adapter | `EXTENSION-PROPOSAL-VISION.md#T-AG-1` | done | `1077ba9` | `TestAnthropicMessagesAdapter` | Live Claude Code gateway test | `/anthropic/v1/messages`, `count_tokens`, `models`, SSE + context guard |
| T-AG-2 | Mode A launcher profile (`claude-tiiny`) | `EXTENSION-PROPOSAL-VISION.md#T-AG-2` | done | `a5d547c` | `TestClaudeModeAClientConfig` | Live `claude --settings` | `~/.claude/tiiny.json` profile, kill switches, unsupported notice |
| T-AG-5 | Other agentic program profiles | `EXTENSION-PROPOSAL-VISION.md#T-AG-5` | done | `e6723e8` | `TestAgentClientConfigProfiles` | Live agent CLI profiles | Codex, OpenCode, Aider, Cline, Continue, Zed, Copilot, Goose, Gemini/Cursor MCP |
| T-AG-6 | API keys separation & ephemeral tokens | `EXTENSION-PROPOSAL-VISION.md#T-AG-6` | done | `d51af62` | `TestAPIKeySeparationAndEphemeralToken` | Live `apiKeyHelper` | `x-api-key` + `Bearer`, `cli token --ttl`, upstream keys in `0600` secrets |
| T-AG-7 | Savings view & coding-agent test suite | `EXTENSION-PROPOSAL-VISION.md#T-AG-7` | done | `6ca88f4` | `TestTokenSavingsAndCodingAgentSuite` | Live `/stats` & Telegram digest | Local vs cloud tokens, cost avoided, `coding-agent` test suite. Noted 2026-12-10: `/stats` carries `savings_digest`; the separate digest text function had no caller and was removed, so no Telegram digest is sent |
| T-AG-3 | Hybrid router (local + Anthropic API key) | `EXTENSION-PROPOSAL-VISION.md#T-AG-3` | done | `3ae91af` | `TestHybridAnthropicRouter` | Live hybrid `/model` switch | `claude-*` passthrough with `ANTHROPIC_UPSTREAM_API_KEY` only (no OAuth proxy) |
| T-AG-8 | Agent setup docs, skills & safety notes | `EXTENSION-PROPOSAL-VISION.md#T-AG-8` | done | `e6fdfca` | `scripts/verify.sh` | — | `go-bridge/agents-setup.md`, `skills/*`, unsupported-by-Anthropic warning |
| U1 | Generic server-side agent loop | `EXTENSION-PROPOSAL-VISION.md#U1` | done | `3e84314` | `TestAgentRuntimeLoop` | Live `tiiny-agent` stream | Unified loop + SSE + injection guard; replaces `handleChatWithWebTools` |
| U2 | Agents as data (`/router/agents` + WebUI) | `EXTENSION-PROPOSAL-VISION.md#U2` | done | `5a5418e` | `TestAgentDefinitionsCRUD` | Live WebUI Agents tab | `/router/agents` CRUD, config export/import, WebUI Agents tab |
| U8 | Observability for agents | `EXTENSION-PROPOSAL-VISION.md#U8` | done | `d1b1e98` | `TestAgentTracesAndMetrics` | Live SSE run trace | Bounded traces, redacted args, Markdown/JSON export, replay, `/metrics` |
| U4 | Durable, long-running agent jobs | `EXTENSION-PROPOSAL-VISION.md#U4` | done | `364ad7d` | `TestAgentDurableJobsAndApprovals` | Live approval + resume | Step checkpoints, resume/cancel, L-TG-1 approval gate, NPU priority |
| U3 | Agent triggers (cron, webhook, TG, events) | `EXTENSION-PROPOSAL-VISION.md#U3` | in-progress | `3c51fc2` | `TestAgentTriggers` | Live webhook/cron trigger | Schedule, `POST /router/agents/<name>/run`, Telegram, events, MCP. Corrected 2026-12-10: `runScheduledAgentTick` and `emitBridgeEvent` have no production caller, so schedule and event triggers never fire; the manual trigger `POST /router/agents/<name>/run`, Telegram `/agent` and MCP `agent_run` work |
| U7 | Built-in agents | `EXTENSION-PROPOSAL-VISION.md#U7` | done | `857bf59` | `TestBuiltinAgents` | Live built-in agent runs | `research`, `ops`, `briefing`, `model-scout`, `inbox`, `code-review`, `security-triage`, `telegram-assistant`, `web` |
| U6 | Tools agents can use | `EXTENSION-PROPOSAL-VISION.md#U6` | in-progress | `97c5e80` | `TestAgentExternalToolsAndRunner` | Live `tiiny-bridge runner` | Bridge tools, external MCP, SSRF-safe HTTP allowlist, opt-in PC runner. Corrected 2026-12-10: bridge tools and the allowlisted `http_request` tool are wired into the runtime; the external MCP registry and the PC runner (`executePCRunnerCommand`) are called only by the test, and there is no `runner` CLI command |
| U5 | Multi-agent patterns | `EXTENSION-PROPOSAL-VISION.md#U5` | done | `7db2c85` | `TestMultiAgentPatterns` | Live planner->worker->reviewer | Planner->workers->reviewer, optional hybrid planner, opt-in debate |
| U9 | Agent interoperability | `EXTENSION-PROPOSAL-VISION.md#U9` | done | `1c32eb1` | `TestAgentInterop` | Live A2A / MCP resources | Responses built-in tools, MCP resources/prompts, A2A card, Tiiny store inventory |
| U10 | Safety rules for the runtime | `EXTENSION-PROPOSAL-VISION.md#U10` | done | `ce54f26` | `TestAgentSafetyRules` | Live `X-EGRESS: local` test | Default-deny tools, recursion depth, `egress: local`, secret redaction |
| S-MCP-1 | MCP tool registry | `EXTENSION-PROPOSAL-VISION.md#S-MCP-1` | done | `0e7d88e` | `TestMCPLocalTokenSavingTools` | — | Unified `mcpToolList()` |
| S-MCP-2 | MCP stdio transport (`--mcp-stdio`) | `EXTENSION-PROPOSAL-VISION.md#S-MCP-2` | done | `0e7d88e` | `TestRemoteCLICommands` | — | `runMCPStdio` |
| S-MCP-3 | MCP job status/result tools | `EXTENSION-PROPOSAL-VISION.md#S-MCP-3` | done | `364ad7d` | `TestAgentDurableJobsAndApprovals` | — | `job_status`, `job_result` |
| S-MCP-4 | MCP HTTP transport (`POST /mcp`) | `EXTENSION-PROPOSAL-VISION.md#S-MCP-4` | done | `0e7d88e` | `go test ./...` | — | `handleMCPHTTP` |
| S-MCP-5 | MCP resources & prompts | `EXTENSION-PROPOSAL-VISION.md#S-MCP-5` | done | `1c32eb1` | `TestAgentInterop` | — | `resources/list`, `prompts/list` |
| S-MCP-6 | MCP bridge tools parity | `EXTENSION-PROPOSAL-VISION.md#S-MCP-6` | done | `0e7d88e` | `go test ./...` | — | `tiiny_chat`, `tiiny_health`, `tiiny_stats`, etc. |
| S-MCP-7 | External MCP server aggregation | `EXTENSION-PROPOSAL-VISION.md#S-MCP-7` | in-progress | `97c5e80` | `TestAgentExternalToolsAndRunner` | — | `registerExternalMCP`, `listExternalMCP`. Corrected 2026-12-10: both functions are called only by the test; nothing in the bridge registers or queries an external MCP server |
| S-MCP-8 | MCP auth & scope enforcement | `EXTENSION-PROPOSAL-VISION.md#S-MCP-8` | done | `c51f843`, `1e59164` | `TestMCPSideEffectPermissionsAreTableDriven`, `TestMCPClientTokenCannotSetRoute` | — | Admin-only route/webapp/agent/local-task effects; read-only stays available |
| S-MCP-9 | MCP setup docs (`mcp-setup.md`) | `EXTENSION-PROPOSAL-VISION.md#S-MCP-9` | done | `0e7d88e` | — | — | `go-bridge/mcp-setup.md` |
| E-TG-1 | Telegram streaming `editMessageText` | `EXTENSION-PROPOSAL-VISION.md#E-TG` | in-progress | `f788498` | Same as `T2` | Live Telegram | Same as `T2`. Corrected 2026-12-10: see `T2` |
| E-TG-2 | Telegram inline keyboards | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `go test ./...` | Live `/menu` | Same as `T1` |
| E-TG-3 | Telegram per-chat memory | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | Live multi-turn | Same as `T3` |
| E-TG-4 | Telegram UTF-16 chunking | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `TestTelegramUTF8Split` | — | Same as `T0a` |
| E-TG-5 | Telegram media (photo/voice/TTS) | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `go test ./...` | Live media | Same as `T5` |
| E-TG-6 | Telegram `setMyCommands` | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `f788498` | `go test ./...` | Live `/` | Same as `T6` |
| E-TG-7 | Telegram proactive alerts | `EXTENSION-PROPOSAL-VISION.md#E-TG` | needs-hardware | `20c67aa`, `7ca6698` | Same as `T7` | Live Telegram | Same as `T7`. Implemented; live check open |
| E-TG-8 | Telegram role tiers | `EXTENSION-PROPOSAL-VISION.md#E-TG` | needs-hardware | `4c0024f` | Same as `T8` | Live multi-user | Same as `T8`. Implemented; live check open |
| E-TG-9 | Telegram modular refactor | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `go test ./...` | — | Same as `T9` |
| E-TG-10 | Telegram destructive 2FA | `EXTENSION-PROPOSAL-VISION.md#E-TG` | done | `0e7d88e` | `go test ./...` | Live Confirm | Same as `T0c` / `L-TG-1` |
| S2 | Serverless webhook receiver | `EXTENSION-PROPOSAL.md#S2` | done | `341c2f6` | `node --check` | `npx tgcloud run` | `tgcloud-bot` message handler |
| S3 | Serverless KV state | `EXTENSION-PROPOSAL.md#S3` | done | `5fa3d8c` | `node --check` | `npx tgcloud run` | `kv_secrets.js` |
| S4 | Serverless health cron | `EXTENSION-PROPOSAL.md#S4` | done | `5fa3d8c` | `node --check` | `npx tgcloud tasks` | `bridge_health.js` |
| S5 | Serverless Mini App UI | `EXTENSION-PROPOSAL.md#S5` | done | `28edc61` | `tgcloud-bot/tgcloud/tests/sv5.test.mjs` (`whitelist is default deny and accepts configured or database IDs`, `message splitting preserves surrogate pairs`, `model command parser is allowlisted`, `serverless approval callbacks are bounded and parsed`) | `npx tgcloud push` | Same as `SV5`. Corrected 2026-12-10: no Playwright test is in the repository |
| H1 | Quickstart & README polish | `EXTENSION-PROPOSAL.md#H1` | done | `0e7d88e` | — | — | `README.md` |
| H2 | Architecture & endpoint table | `EXTENSION-PROPOSAL.md#H2` | done | `0e7d88e` | — | — | `README.md` & `SPEC.md` |
| H3 | Function size & clean code audit | `EXTENSION-PROPOSAL.md#H3` | done | `0e7d88e` | `go vet ./...` | — | Modularized files |
| H4 | `test_bridge.sh` live smoke suite | `EXTENSION-PROPOSAL.md#H4` | needs-hardware | — | `bash -n test_bridge.sh` | Live `test_bridge.sh` | Requires live router |
| H5 | OpenWrt `procd` init hardening | `EXTENSION-PROPOSAL.md#H5` | done | `c51f843` | `sh -n tiiny-bridge.openwrt` | — | `tiiny-bridge.openwrt` |
| H6 | Build & release script | `EXTENSION-PROPOSAL.md#H6` | done | `0e7d88e` | `sh -n build-openwrt-wr1043nd-v1.sh` | — | ImageBuilder script |
| X1 | Virtual `Host:` subdomain dispatch | `EXTENSION-PROPOSAL.md#X1` | done | `0e7d88e` | `TestHostBasedRouting` | — | `domains.go` |
| K1-skill | `tiiny-bridge-ops` skill | `EXTENSION-PROPOSAL.md#K1` | done | `0e7d88e` | — | — | `skills/tiiny-bridge-ops/SKILL.md` |
| K2-skill | `tiiny-client-setup` & `tiiny-token-budget` | `EXTENSION-PROPOSAL.md#K2` | done | `e6fdfca` | — | — | `skills/` |
| R1-res | Research query planner | `EXTENSION-PROPOSAL.md#R1` | done | `f788498` | `TestResearchFIMAndPWA` | Live `/router/research` | `research.go` |
| R2-res | Research web search & fetch | `EXTENSION-PROPOSAL.md#R2` | done | `f788498` | `TestResearchFIMAndPWA` | — | `research.go` + SSRF checks |
| R3-res | Research citation synthesis | `EXTENSION-PROPOSAL.md#R3` | done | `f788498` | `TestResearchFIMAndPWA` | — | `research.go` |
| R4-res | Research WebUI & Telegram view | `EXTENSION-PROPOSAL.md#R4` | done | `0909213` | Manual | Live `/research` | `webui.html` |
| N10 | WebUI onboarding wizard | `EXTENSION-PROPOSAL.md#N10` | todo | — | — | Fresh boot wizard | Same as `W8`. Corrected 2026-12-10: see `W8` |
| N12 | TLS/DynDNS auto-setup | `EXTENSION-PROPOSAL.md#N12` | done | `0e7d88e` | `TestDynDNSAndSelfSignedCert` | Live HTTPS | `https_dyndns.go` |
| N13 | Secret preflight scanner | `EXTENSION-PROPOSAL.md#N13` | done | `ccbc2ef` | `preflight-secrets.sh` | — | `scripts/preflight-secrets.sh` |
| N14 | `SECURITY.md` disclosure policy | `EXTENSION-PROPOSAL.md#N14` | done | `cbf45d9` | — | — | `SECURITY.md` |
| E1 | OpenAI error normalization | `EXTENSION-PROPOSAL.md#E1` | done | `0e7d88e` | `TestNormalizeErrorBytes` | — | `normalizeErrorBytes` |
| E2 | `529` overloaded backoff retry | `EXTENSION-PROPOSAL.md#E2` | done | `0e7d88e` | `go test ./...` | — | Retry loop in `main.go` |
| E3 | Streaming upload pass-through | `EXTENSION-PROPOSAL.md#E3` | done | `0e7d88e` | `TestMultipartASRAutoLoadAndHelperResponses` | — | No RAM buffering |
| E4 | Offline mode clear errors | `EXTENSION-PROPOSAL.md#E4` | done | `0e7d88e` | `TestOfflineModeDisablesWebTools` | — | `--offline` |
| E5 | Tailscale-only bind mode | `EXTENSION-PROPOSAL.md#E5` | done | `0e7d88e` | `go test ./...` | Live Tailscale | `--tailscale-only` |
| V1 | Token-efficient agent docs | `EXTENSION-PROPOSAL-VISION.md#V1` | done | `0e7d88e` | — | — | `AGENTS.md` |
| V2-vis | Vision roadmap & master order | `EXTENSION-PROPOSAL-VISION.md#V2` | done | `0e7d88e` | — | — | `EXTENSION-PROPOSAL-VISION.md` |
| V3-vis | Clean code skill | `EXTENSION-PROPOSAL-VISION.md#V3` | done | `0e7d88e` | — | — | `skills/agile-clean-code/SKILL.md` |
| V4 | Continuous changelog discipline | `EXTENSION-PROPOSAL-VISION.md#V4` | done | `0e7d88e` | — | — | `CHANGELOG.md` |
| H-WIDE-6 | HF model metadata cache | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-6` | done | `0e7d88e` | `TestHFResolveOracleAndSSRF` | — | `hf_wide.go` |
| H-WIDE-8 | HF GGUF WebUI modal & search | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-8` | done | `0909213` | Manual | Live HF search | `webui.html` |
| L3 | Disconnect reason classification | `EXTENSION-PROPOSAL-VISION.md#L3` | done | `0e7d88e` | `TestClassifyDisconnectReason` | — | `logbuf.go` |
| F4 | Tiiny native app discovery | `EXTENSION-PROPOSAL-VISION.md#F4` | done | `0e7d88e` | `go test ./...` | Live Tiiny | `discover.go` |
| F5 | Multimodal OCR/TTS/ASR routing | `EXTENSION-PROPOSAL-VISION.md#F5` | done | `0e7d88e` | `TestMultipartASRAutoLoadAndHelperResponses` | Live media | `main.go` |
| F6 | Remote CLI (`--cli`) | `EXTENSION-PROPOSAL-VISION.md#F6` | done | `0e7d88e` | `TestRemoteCLICommands` | — | `cli.go` |
| F7 | TiinyOS desktop relay | `EXTENSION-PROPOSAL-VISION.md#F7` | done | `90a791b` | `go test ./...` | Live TiinyOS | `tiinyos.go` |
| F8 | Direct LAN PC setup script | `EXTENSION-PROPOSAL-VISION.md#F8` | done | `0e7d88e` | `bash -n setup-direct-lan-pc.sh` | — | `scripts/setup-direct-lan-pc.sh` |
| F10 | QR code SVG generator | `EXTENSION-PROPOSAL-VISION.md#F10` | done | `0e7d88e` | `TestEncodeQRSvg` | — | `qr.go` |
| X-MOCK | Offline mock upstream mode | `EXTENSION-PROPOSAL-VISION.md#X-MOCK` | done | `27670eb` | `TestMockModelIsDeterministicAndServedLocally`, stream/protocol tests | — | OpenAI/Responses/Anthropic/Ollama deterministic streams |
| X-REDACT | PII/secret log redaction | `EXTENSION-PROPOSAL-VISION.md#X-REDACT` | done | `ce54f26` | `TestAgentSafetyRules` | — | `redactToolArgs` + secret preflight |
| X-KIOSK | Read-only kiosk WebUI mode | `EXTENSION-PROPOSAL-VISION.md#X-KIOSK` | done | `6b1dcb4` | `TestKioskTokenAllowsOnlyReadOnlyRequests`, Playwright kiosk check | Live kiosk | Dedicated token + `?kiosk=1` |
| X-BOTCORE | Shared bot core for TG/CLI | `EXTENSION-PROPOSAL-VISION.md#X-BOTCORE` | done | `0e7d88e` | `go test ./...` | — | `telegram_ext.go` |
| X-EGRESS | Local-only egress enforcement | `EXTENSION-PROPOSAL-VISION.md#X-EGRESS` | done | `ce54f26` | `TestAgentSafetyRules` | — | `egress: local` in `agent_runtime.go` |
| X-SCENARIOS | End-to-end scenario matrix | `EXTENSION-PROPOSAL-VISION.md#X-SCENARIOS` | needs-hardware | — | — | Live 40-scenario run | Requires real router + Tiiny |
| J5 | Read-only project root allowlist | `EXTENSION-PROPOSAL-VISION.md#J5` | done | `e213d3a` | `TestMCPLocalTokenSavingTools` | — | `safeProjectPath` |
| J6 | Secret-file exclusion in tools | `EXTENSION-PROPOSAL-VISION.md#J6` | done | `e213d3a` | `TestMCPLocalTokenSavingTools` | — | `isDeniedSecretPath` |
| J7 | Audit trail for security tools | `EXTENSION-PROPOSAL-VISION.md#J7` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `auditSnapshot` |
| J8 | Triage agent (`security-triage`) | `EXTENSION-PROPOSAL-VISION.md#J8` | done | `857bf59` | `TestBuiltinAgents` | — | `agent_builtin.go` |
| J9 | Kali/BlackArch docs | `EXTENSION-PROPOSAL-VISION.md#J9` | done | `0e7d88e` | — | — | `go-bridge/agents-setup.md` |
| L-TG-3 | Telegram alerts (`P11`/`T7`) | `EXTENSION-PROPOSAL-VISION.md#L-TG-3` | needs-hardware | `20c67aa`, `7ca6698` | Same as `P11` | Live Telegram | Requires bot token. Implemented as plain alert messages to the allowed users, without buttons; live check open |
| L-TG-4 | Telegram `/hf_pull` streaming | `EXTENSION-PROPOSAL-VISION.md#L-TG-4` | done | `0e7d88e` | `go test ./...` | Live `/hf_pull` | `tgPullHFOllamaAsync` |
| L-TG-5 | Telegram forwarded content | `EXTENSION-PROPOSAL-VISION.md#L-TG-5` | done | `2e5a79d` | `TestProcessForwardedTextUsesDeterministicModel`, `TestSaveForwardedTextToVault` | Live forward | Text/photo/voice/document action menu |
| L-TG-6 | Telegram topic/agent command | `EXTENSION-PROPOSAL-VISION.md#L-TG-6` | done | `3e84314` | `go test ./...` | Live `/agent` | `/agent` in `telegram_ext.go` |
| L-TG-7 | Telegram `/client_config` redact | `EXTENSION-PROPOSAL-VISION.md#L-TG-7` | done | `0e7d88e` | `go test ./...` | — | `redactTelegramSecrets` |
| L-TG-8 | Telegram `/ask` & `/models` | `EXTENSION-PROPOSAL-VISION.md#L-TG-8` | done | `0e7d88e` | `go test ./...` | Live `/ask` | `telegram.go` |
| L-TG-9 | Telegram `/load` & `/unload` | `EXTENSION-PROPOSAL-VISION.md#L-TG-9` | done | `0e7d88e` | `go test ./...` | Live `/load` | `telegram.go` |
| L-TG-10 | Telegram `/usage` & `/status` | `EXTENSION-PROPOSAL-VISION.md#L-TG-10` | done | `0e7d88e` | `go test ./...` | Live `/status` | `telegram.go` |
| L-TG-11 | Telegram `/web` search | `EXTENSION-PROPOSAL-VISION.md#L-TG-11` | done | `0e7d88e` | `go test ./...` | Live `/web` | `telegram.go` |
| L-TG-12 | Telegram `/interrupt` | `EXTENSION-PROPOSAL-VISION.md#L-TG-12` | done | `0e7d88e` | `go test ./...` | Live `/interrupt` | `telegram.go` |
| L-TG-13 | Telegram `/new` & `/regenerate` | `EXTENSION-PROPOSAL-VISION.md#L-TG-13` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | Live `/new` | `telegram_ext.go` |
| L-TG-14 | Telegram webhook + polling modes | `EXTENSION-PROPOSAL-VISION.md#L-TG-14` | done | `0e7d88e` | `go test ./...` | Live webhook | `telegram.go` |
| WF4 | Wi-Fi client list & signal | `EXTENSION-PROPOSAL-VISION.md#WF4` | todo | — | — | Live `KEEP_WIFI=1` | Requires OpenWrt Wi-Fi. Corrected 2026-12-10: no client list or signal code exists (no `iwinfo` or `assoclist` call) |
| WF7 | Wi-Fi scan UI | `EXTENSION-PROPOSAL-VISION.md#WF7` | needs-hardware | `7aebbe2` | `TestTGExtendedCommandMatrix`, `TestWebUIActionsAreRegistered` | Live WebUI scan | Requires live Wi-Fi. Implemented (WebUI `wifiScan` for the Tiiny Wi-Fi list, Telegram `/wifi_scan`); live check open |
| WF8 | Wi-Fi secret redaction in logs | `EXTENSION-PROPOSAL-VISION.md#WF8` | done | `0e7d88e` | `go test ./...` | — | `WF2` password msg delete |
| WF9 | Transport status `/router/transport` | `EXTENSION-PROPOSAL-VISION.md#WF9` | done | `0e7d88e` | `TestTransportFailoverHysteresis` | — | `watchdog.go` |
| WF10 | Direct PC Ethernet script | `EXTENSION-PROPOSAL-VISION.md#WF10` | done | `0e7d88e` | `bash -n setup-direct-lan-pc.sh` | — | `scripts/setup-direct-lan-pc.sh` |
| P-OPS | Ops agent & allowlisted repair | `EXTENSION-PROPOSAL-VISION.md#P-OPS` | done | `857bf59` | `TestBuiltinAgents` | Live `ops` agent | `agent_builtin.go` (`ops`) |
| Q2 | Model capability profiles | `EXTENSION-PROPOSAL-VISION.md#Q2` | done | `0e7d88e` | `TestRouterClientConfig` | — | `router_admin.go` profiles |
| Q3 | Tool-call normalization | `EXTENSION-PROPOSAL-VISION.md#Q3` | done | `4eb8701` | `TestInvalidToolJSONRetriesOnceAndNormalizes`, `TestNormalizeToolResponseTextAndAnthropicBlocks` | — | Tool emulation + one repair retry |
| Q5 | Context compaction | `EXTENSION-PROPOSAL-VISION.md#Q5` | done | `1077ba9` | `TestAnthropicMessagesAdapter` | — | `applyAnthropicContextGuard` |
| Q6 | Streaming usage & latency stats | `EXTENSION-PROPOSAL-VISION.md#Q6` | done | `1077ba9` | `TestAnthropicMessagesAdapter` | — | `tokens.go` |
| Q7 | FIM completions `/v1/fim/completions` | `EXTENSION-PROPOSAL-VISION.md#Q7` | done | `f788498` | `TestResearchFIMAndPWA` | Live FIM | Same as `X-FIM` |
| Q8 | Prompt caching / prefix hints | `EXTENSION-PROPOSAL-VISION.md#Q8` | done | `1077ba9` | `TestAnthropicMessagesAdapter` | — | Safely accepts `cache_control` |
| SW-2 | Codex CLI profiles & setup | `EXTENSION-PROPOSAL-VISION.md#SW-2` | done | `edc8a63f50efc0cffb54d0e7826e670b48619ece` | `TestCodexSwitchProfilesAndSetup` | Live `codex --profile tiiny` | `mode=profile|default`, `[profiles.tiiny-fast]`, `cli codex-setup` |
| SW-1 | Bridge-side `route_mode` per client | `EXTENSION-PROPOSAL-VISION.md#SW-1` | done | `4ea6caf`, `1e59164`, `709f392`, `db6caaf` | `TestRouteModeValidationAndAdminErrors`, `TestRouteModeExpiryUsesInjectedClock`, `TestMCPClientTokenCannotSetRoute`, `TestTelegramRouteRequiresAdminChatAndUsesExplicitClient`, `TestCloudRouteDeniedWithoutCloudScope`, `TestCloudRouteDeniedOverBudget`, `TestCloudRouteNonCloudPathsStayLocal`, `TestCloudRouteRecordsAnthropicStreamingUsage`, `TestClaudeModelStreamRecordsCloudUsage`, `TestCloudRouteAsksOpenAIForStreamUsage`, `TestCloudRouteRecordsResponsesStreamUsage`, `TestCloudUsageRecorderKeepsBoundedLine`, `TestCloudUsageCountsAnthropicCacheTokens`, `TestClaudeModelJSONRecordsCacheTokens`, `TestCloudRouteRecordsStreamingUsage`, `TestCloudRouteKeepsUploadsLocal` | Live `/router/route` + `--for` | Admin-scoped MCP/Telegram, deterministic TTL, cloud API-key-only, served-by, scope/budget/path enforcement |
| SW-4 | One switch command (`cli use`) | `EXTENSION-PROPOSAL-VISION.md#SW-4` | done | `38acf50c0d26e23abbcbf2aab5c3579cf000d428` | `TestCLIUseSwitchCommand`, `TestWebUIRoutingPanelAndKioskRoutePolicy`, `scripts/verify.sh` | Live `cli use` + WebUI switch | CLI and WebUI route controls, cloud confirmation, kiosk read-only view |
| SW-3 | Other tools switch profiles | `EXTENSION-PROPOSAL-VISION.md#SW-3` | done | `92ee7aa74b8f9ec23129db539434dbea747d81d1` | `TestAgentClientConfigProfiles`, `scripts/verify.sh` | Live tool profiles | Goose env hints, Cursor dual profile, Roo coverage, verification notes |
| SW-5 | Switch safety, aliases & quality | `EXTENSION-PROPOSAL-VISION.md#SW-5` | done | `34bc57372c45a58b4db79155bf177cce635832a1` | `TestSwitchSafetyAndAliases`, `TestClientHeaderIgnoredForNonAdmin`, `TestClientHeaderHonouredForAdmin`, `TestRouteStorePersistsAndDropsExpired`, `TestCloudBudgetStatsAndAlerts`, `scripts/verify.sh` | Live `coding-agent` suite + restart | `/router/route/aliases`, atomic persistence, cloud budget stats/alerts, local egress, quality guard, admin-only client header, setup docs |
| V-LM-1 | Tiiny local hook mode | `EXTENSION-PROPOSAL-VISION.md#Part V` | done | `1a40c01625130cb885c717041dfbb8f635733846`, `088ca0b5ac1d39f662d97c757993cc994d1741e1` | `TestLocalSessionReturnsPCToolCallsAndFinalAnswer`, `TestLocalHookFlagOutputAndLongAnswerArtifact`, `TestLocalPCToolsRejectSecretsAndPathEscape` | Live Claude hook | Exact block JSON, bounded sessions, read-only PC tools, `.tiiny/` outputs |
| V-LM-4 | Local mode tests and docs | `EXTENSION-PROPOSAL-VISION.md#Part V` | done | `81cdd28117d434cb7c65ddee5af1720cf9ed0f2c` | `TestLocalModeExpiryAndInstall`, local-mode test set, `scripts/verify.sh` | Live `/tiiny` workflows | Hook, failure policy, path allowlist, expiry, docs/skills |
| V-LM-2 | MCP delegation mode | `EXTENSION-PROPOSAL-VISION.md#Part V` | done | `f579fe733df20b53321bea7d01a6de6aac2c4fbf`, `7d7113a928ecd1c7c543a9c19df6be438f7bbcbd` | `TestLocalAgentTaskMCPUsesPCReadOnlyTools` | Live `/tiiny-delegate` | PC-side local task loop, read-only tools, patch/savings output |
| V-LM-3 | Full local Claude gateway | `EXTENSION-PROPOSAL-VISION.md#Part V` | done | `6539d17436b2cdba3946c6974409779d26b55805` | `TestClaudeTiinyLauncherUsesBridgeOnly` | Live `claude-tiiny` | Anthropic adapter; cloud-env scrub + unsupported note |
| I18N-1 | Message catalog core, language selection, `/i18n` endpoint | Owner request 2026-12-10 ([I18N.md](I18N.md)) | done | `bfae076` | `TestEmbeddedLocaleFilesFollowTheRules`, `TestI18nFallbackOrderAndPlaceholders`, `TestI18nCacheKeepsAtMostFourLocales`, `TestI18nEndpoints`, `TestDefaultLanguageFlag` | — | `go-bridge/locales/<lang>.json`, `--lang` / `TIINY_LANG`; see `docs/TRANSLATING.md` |
| I18N-2 | Telegram bot texts through the catalog | Owner request 2026-12-10 ([I18N.md](I18N.md)) | done | `3e2e6cc` | `TestTelegramReplyLanguageFollowsLanguageCode`, `TestHungarianTelegramWordingIsPreserved`, `TestCatalogKeysMatchGoSources` | Live bot reply in both languages | Fixed replies done; error values, diagnostics and model prompts stay English (listed in the task card) |
| I18N-3 | WebUI language switch and translatable shell | Owner request 2026-12-10 ([I18N.md](I18N.md)) | in-progress | `6e21a71` | `TestWebUIServesLanguageLoaderAndSelector`, `TestWebUILoaderNeverWritesHTML`, `TestWebUIKeysExistAndMatchInlineEnglish` | Browser check on the router | Loader, selector, title, tabs, headings and main buttons done; secondary buttons, labels and JavaScript-built strings remain. Noted 2026-12-10: accessible names and confirmation dialogs are translated as well; the counts are in `I18N.md` |
| I18N-4 | Telegram Serverless bot and Mini App translations | Owner request 2026-12-10 ([I18N.md](I18N.md)) | todo | — | — | — | `tgcloud-bot/` not started |
