# Implementation Status (One Row Per ID)

Status values: `todo`, `in-progress`, `done`, `blocked`, `needs-owner`, `needs-hardware`.

| ID | Title | Source | Status | Commit(s) | Tests | Live check needed | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P1 | Universal `hf.co/` routing on `/v1` | `EXTENSION-PROPOSAL.md#P1` | done | `0e7d88e` | `TestHFRoutingAuthAndGuardrails` | Live `hf.co/` stream | Table-driven `resolveInferenceTarget` |
| P2 | Auto-start `wa-openwebui` on demand | `EXTENSION-PROPOSAL.md#P2` | done | `0e7d88e` | `TestRouterHFOllamaFallback` | Stopped `wa-openwebui` | Single-flight + 30s up cache |
| P3 | Memory-fit preflight for GGUF pulls | `EXTENSION-PROPOSAL.md#P3` | done | `0e7d88e` | `TestHFResolveOracleAndSSRF` | Oversize pull | `--ollama-max-model-gb` (default 30) |
| P3b | Sharded GGUF support | `EXTENSION-PROPOSAL.md#P3b` | done | `0e7d88e`, `3480faa` | `TestHFResolveOracleAndSSRF` | Live merge + upload | `scripts/gguf-merge-import.sh` (POSIX shell) |
| P4 | Upstream quirk adapters | `EXTENSION-PROPOSAL.md#P4` | done | `0e7d88e` | `TestMultipartASRAutoLoadAndHelperResponses` | Live Base TTS & ASR | `isBaseTTSModel` + 4KB multipart peek |
| P5 | WebUI HF & video additions | `EXTENSION-PROPOSAL.md#P5` | done | `0909213` | Manual / JS | Open WebUI HF panel | Delegated listeners + `esc()` |
| P6 | Router robustness (WR1043ND) | `EXTENSION-PROPOSAL.md#P6` | done | `0e7d88e` | `go test ./...` | Flash + `/tmp` check | `GOMEMLIMIT=14MiB`, offline errors |
| P7 | Unified model catalog `/v1/models` | `EXTENSION-PROPOSAL.md#P7` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live NPU + Ollama | `owned_by` + 10s cache |
| P8 | Fallback routing chain | `EXTENSION-PROPOSAL.md#P8` | in-progress | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live `529` fallback | `resolveFallbackModel` exists; `doProxy` retry loop pending |
| P9 | Per-client quotas & rate limits | `EXTENSION-PROPOSAL.md#P9` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | — | `--client-tokens` `:rpm=N:tpd=N`, `429` |
| P10 | Observability (`/metrics`, SSE logs) | `EXTENSION-PROPOSAL.md#P10` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/metrics` scrape | Prometheus text + SSE `/router/logs/stream` |
| P11 | Health alerts to Telegram | `EXTENSION-PROPOSAL.md#P11` | needs-hardware | — | — | Live Telegram alert | Requires live Telegram bot token |
| P12 | Request queue with visibility | `EXTENSION-PROPOSAL.md#P12` | needs-hardware | `0e7d88e` | `acquireInferenceSlot` | Live concurrent load | NPU mutex queue active; FIFO depth pending |
| P13 | Rerank and RAG helpers | `EXTENSION-PROPOSAL.md#P13` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live embeddings rerank | `POST /v1/rerank` cosine similarity |
| P14 | MCP expansion | `EXTENSION-PROPOSAL.md#P14` | done | `0e7d88e` | `TestRemoteCLICommands` | Live MCP client | Includes `tiiny_model_test` |
| P15 | Config backup and restore | `EXTENSION-PROPOSAL.md#P15` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Reflash restore test | `GET /router/config/export`, `POST /router/config/import` |
| P16 | Compatibility test suite | `EXTENSION-PROPOSAL.md#P16` | needs-hardware | — | `test_bridge.sh` | Live `test_bridge.sh` | Unit tests pass; live device matrix pending |
| W1 | WebUI navigation & tabs | `EXTENSION-PROPOSAL.md#W1` | done | `0909213` | Manual | Open WebUI tabs | Tabbed UI |
| W2 | Dashboard home & sparklines | `EXTENSION-PROPOSAL.md#W2` | needs-hardware | — | — | Live `/stats` sparkline | Live router telemetry check pending |
| W3 | Playground upgrade | `EXTENSION-PROPOSAL.md#W3` | needs-hardware | — | — | Live chat compare | Live multi-model playground check pending |
| W4 | Model manager unified table | `EXTENSION-PROPOSAL.md#W4` | done | `0909213` | Manual | Live Model Lab | Model Lab + HF Ollama list |
| W5 | Live logs SSE viewer | `EXTENSION-PROPOSAL.md#W5` | done | `0909213` | Manual | Live SSE tail | `EventSource` `/router/logs/stream` |
| W6 | Usability & accessibility | `EXTENSION-PROPOSAL.md#W6` | done | `0909213` | Manual | Keyboard nav check | Focus-visible, reduced-motion, ARIA |
| W7 | PWA / mobile manifest & SW | `EXTENSION-PROPOSAL.md#W7` | done | `f788498` | `TestResearchFIMAndPWA` | Install on phone | `/manifest.json` + `/sw.js` |
| W8 | Onboarding wizard | `EXTENSION-PROPOSAL.md#W8` | needs-hardware | — | — | Fresh boot wizard | Requires fresh WR1043ND flash without token |
| T0a | UTF-16-safe Telegram split | `EXTENSION-PROPOSAL.md#T0a` | done | `0e7d88e` | `TestTelegramUTF8Split` | — | `utf16RuneUnits` + emoji test |
| T0b | Base TTS `voice` fix | `EXTENSION-PROPOSAL.md#T0b` | done | `0e7d88e` | `go test ./...` | Live Base TTS | `isBaseTTSModel` |
| T0c | Destructive command confirm | `EXTENSION-PROPOSAL.md#T0c` | done | `0e7d88e` | `go test ./...` | Live Telegram button | `tgRequestConfirm` |
| T0d | No secrets in `tgcloud-bot` | `EXTENSION-PROPOSAL.md#T0d` | done | `341c2f6`, `5fa3d8c` | `preflight-secrets.sh` | — | Placeholders only + `kv` storage |
| T1 | Inline keyboards & callbacks | `EXTENSION-PROPOSAL.md#T1` | done | `0e7d88e` | `go test ./...` | Live `/menu` tap | `/menu` + `callback_query` |
| T2 | Telegram streaming edits | `EXTENSION-PROPOSAL.md#T2` | done | `f788498` | `go test ./...` | Live Telegram edit | `tgSendTyping` + `tgEditMessage` |
| T3 | Per-chat conversation memory | `EXTENSION-PROPOSAL.md#T3` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | Live multi-turn chat | `/new`, `/system`, `/model`, `/regenerate` |
| T4 | Telegram formatting | `EXTENSION-PROPOSAL.md#T4` | needs-hardware | — | — | Live MarkdownV2 | Requires live Telegram API parse check |
| T5 | Media inputs/outputs | `EXTENSION-PROPOSAL.md#T5` | done | `0e7d88e` | `go test ./...` | Live photo/voice | Photo OCR + Voice ASR + `/img` + `/tts` |
| T6 | `setMyCommands` at startup | `EXTENSION-PROPOSAL.md#T6` | done | `f788498` | `go test ./...` | Live `/` menu | `tgSetMyCommands` called on bot boot |
| T7 | Proactive alerts & schedules | `EXTENSION-PROPOSAL.md#T7` | needs-hardware | — | — | Live alert | Requires live Telegram bot token |
| T8 | Telegram role tiers | `EXTENSION-PROPOSAL.md#T8` | needs-hardware | — | — | Live multi-user test | Requires multiple live Telegram user IDs |
| T9 | Telegram modular structure | `EXTENSION-PROPOSAL.md#T9` | done | `0e7d88e` | `go test ./...` | — | Split into `telegram_ext.go` |
| S1 | Bridge command forwarder | `EXTENSION-PROPOSAL.md#S1` | done | `0e7d88e`, `341c2f6` | `TestPresetsWebhooksBatchAndTelegramParity` | Live `tgcloud` call | `POST /router/telegram/command` |
| SV1 | `tgcloud` secrets in `kv` (`/setup`) | `EXTENSION-PROPOSAL-VISION.md#SV1` | done | `5fa3d8c` | `node --check` | `npx tgcloud run` | `kv_secrets.js` + `/setup` `deleteMessage` |
| SV2 | `tgcloud` external health watchdog | `EXTENSION-PROPOSAL-VISION.md#SV2` | done | `5fa3d8c` | `node --check` | `npx tgcloud tasks` | `bridge_health.js` cron + alert/recovery |
| SV3 | `tgcloud` dedupe/retries/offline queue | `EXTENSION-PROPOSAL-VISION.md#SV3` | in-progress | `f788498` | `node --check` | `npx tgcloud run` | Async delivery ready; `kv` dedupe pending |
| SV4 | `tgcloud` callbacks & inline mode | `EXTENSION-PROPOSAL-VISION.md#SV4` | done | `f788498` | `node --check` | `npx tgcloud run` | `callback_query.js` + `inline_query.js` |
| SV5 | `tgcloud` static Mini App | `EXTENSION-PROPOSAL-VISION.md#SV5` | in-progress | — | — | `npx tgcloud push` | Static SPA `dist/` not built yet |
| SV6 | `tgcloud` SQLite schema | `EXTENSION-PROPOSAL-VISION.md#SV6` | done | `341c2f6` | `node --check` | `npx tgcloud migrate --dry-run` | `schema.js` |
| SV7 | `tgcloud` deploy & CI | `EXTENSION-PROPOSAL-VISION.md#SV7` | needs-owner | — | — | `npx tgcloud push` | Needs owner `TGCLOUD_TOKEN` |
| N1 | Secure-by-default non-loopback auth | `EXTENSION-PROPOSAL.md#N1` | done | `c51f843` | `TestPreLANBlockers` | LAN `401` check | Refuses open non-loopback start |
| N2 | Scoped client/admin tokens | `EXTENSION-PROPOSAL.md#N2` | done | `c51f843` | `TestPreLANBlockers` | LAN `401` check | Admin token required on `/router/*` |
| N3 | Constant-time token compare | `EXTENSION-PROPOSAL.md#N3` | done | `94bbb13` | `go test ./...` | — | `subtle.ConstantTimeCompare` |
| N4 | Brute-force lockout | `EXTENSION-PROPOSAL.md#N4` | in-progress | `94bbb13` | `go test ./...` | — | Rate-limit quotas active; IP lockout pending |
| N5 | Admin LAN/RFC1918 exposure guard | `EXTENSION-PROPOSAL.md#N5` | done | `c51f843` | `TestPreLANBlockers` | WAN `403` check | `isLANOrLoopback` |
| N6 | HTTP security headers (CSP) | `EXTENSION-PROPOSAL.md#N6` | done | `b98d448` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Browser console check | `applySecurityHeaders` |
| N7 | Auto self-signed TLS | `EXTENSION-PROPOSAL.md#N7` | done | `0e7d88e` | `TestDynDNSAndSelfSignedCert` | Live HTTPS check | `--tls-auto` |
| N8 | Audit ring buffer | `EXTENSION-PROPOSAL.md#N8` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/router/audit` | `auditSnapshot` |
| N9 | WireGuard peer QR & download-once | `EXTENSION-PROPOSAL.md#N9` | done | `0e7d88e`, `0909213` | `TestEncodeQRSvg` | Live `zbarimg` scan | Explicit click QR + `qr.go` |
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
| G-AUTO-4..9,11,12 | 24h soak, AC recovery, safe update | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | 24h soak on router | Requires WR1043ND hardware soak |
| K1 | Remove exploit material from tree | `EXTENSION-PROPOSAL-VISION.md#K1` | done | `50fbd3e`, `f5d7dd5`, `0049efa` | `preflight-secrets.sh --tree` | Owner `git filter-repo` | Tree clean; history scrub commands given |
| K2 | Secret & exploit scanner + `.gitignore` | `EXTENSION-PROPOSAL-VISION.md#K2` | done | `ccbc2ef` | `preflight-secrets.sh --tree` | — | `scripts/preflight-secrets.sh` |
| K3 | Placeholder-only config test | `EXTENSION-PROPOSAL-VISION.md#K3` | done | `9779363` | `TestExampleConfigsContainNoLiveSecrets` | — | Asserts no live secrets in configs |
| K4 | `SECURITY.md` + Security changelog | `EXTENSION-PROPOSAL-VISION.md#K4` | done | `cbf45d9` | — | — | `SECURITY.md` |
| H-WIDE-1 | HF compatibility oracle | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-1` | done | `0e7d88e` | `TestHFResolveOracleAndSSRF` | Live `/router/hf/resolve` | Format/quant/RAM-fit verdict |
| H-WIDE-2 | Toolkit-aware native matcher | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-2` | done | `0e7d88e` | `go test ./...` | Live `/router/hf/compatible` | 6-toolkit base map |
| H-WIDE-3 | Sharded GGUF merge + register | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-3` | done | `0e7d88e`, `3480faa` | `TestHFResolveOracleAndSSRF` | Live `gguf-merge-import.sh` | `/router/hf/ollama/sharded` |
| H-WIDE-4 | Safetensors -> GGUF converter | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-4` | blocked | — | — | — | Blocked by `AGENTS.md` invariant 11 (requires Python `convert_hf_to_gguf.py`) |
| H-WIDE-5 | Direct upload & SSRF-safe `pull-url` | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-5` | done | `0e7d88e`, `55d9cf0` | `TestSSRFProtectionAndRedirects` | Live `pull-url` | DNS/redirect/CGNAT/9891 SSRF checks |
| H-WIDE-7 | Unified model library | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-7` | done | `0e7d88e` | `go test ./...` | Live `/router/models/library` | NPU + Ollama + RAM-fit |
| L1 | Structured, levelled logging | `EXTENSION-PROPOSAL-VISION.md#L1` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `--log-level`, `logEvent` |
| L2 | Filtered query & SSE log stream | `EXTENSION-PROPOSAL-VISION.md#L2` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live SSE tail | `/router/logs/stream` + 128 KB cap |
| L4 | Prometheus metrics `/metrics` | `EXTENSION-PROPOSAL-VISION.md#L4` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | Live `/metrics` scrape | Requests/tokens/disconnects |
| L5 | Audit ring buffer `/router/audit` | `EXTENSION-PROPOSAL-VISION.md#L5` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | Bounded 100-entry ring |
| L6 | Request ID correlation | `EXTENSION-PROPOSAL-VISION.md#L6` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `X-Tiiny-Request-Id` |
| L7 | Diagnostic report bundle | `EXTENSION-PROPOSAL-VISION.md#L7` | done | `0e7d88e` | `TestStructuredLogsMetricsAuditAndReport` | — | `GET /router/logs/report` |
| L8 | WebUI SSE log viewer & CLI `--follow` | `EXTENSION-PROPOSAL-VISION.md#L8` | done | `0e7d88e`, `0909213` | `go test ./...` | Live browser SSE | `EventSource` + `cli logs --follow` |
| M1-M6 | Sequential model test runner & Model Lab | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `0e7d88e`, `0909213` | `TestModelTestSequentialRunner` | Live multi-model run | `modeltest.go`, suites, Markdown export |
| V2 | Webhooks & JSONL Batch API | `EXTENSION-PROPOSAL-VISION.md#V2` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | Live `/v1/batch` | `automation.go` |
| V3 | Prompt presets library | `EXTENSION-PROPOSAL-VISION.md#V3` | done | `0e7d88e` | `TestPresetsWebhooksBatchAndTelegramParity` | — | `/router/presets` |
| F1 | Dual NPU+CPU `--compute-plan` | `EXTENSION-PROPOSAL-VISION.md#F1` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live dual compute | `applyComputePlan` |
| F2 | Cross-modality pipelines | `EXTENSION-PROPOSAL-VISION.md#F2` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live `/router/pipelines` | `pipelines.go` |
| F3 | Vault KB RAG everywhere | `EXTENSION-PROPOSAL-VISION.md#F3` | done | `0e7d88e` | `TestPipelinesComputePlanAndVaultRAG` | Live Vault RAG | `X-Tiiny-RAG: vault` / `rag: true` |
| F9 | Home network AI profiles | `EXTENSION-PROPOSAL-VISION.md#F9` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | `home-assistant`, `obsidian`, `continue`, `zed`, `aider` |
| Part I | Pastel Night WebUI theme | `EXTENSION-PROPOSAL-VISION.md#Part I` | done | `0909213` | Manual | Check 375px + desktop | Pre-paint `localStorage`, WCAG AA |
| J1 | Kali / BlackArch client profiles | `EXTENSION-PROPOSAL-VISION.md#J1` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | `kali` / `blackarch` profiles |
| J2-J3 | `security_audit` preset | `EXTENSION-PROPOSAL-VISION.md#J2` | done | `0e7d88e` | `TestSecurityAuditPresetAndKaliProfile` | — | Defensive tool-output analysis preset |
| J4 | Engagement Vault KB isolation | `EXTENSION-PROPOSAL-VISION.md#J4` | in-progress | — | — | — | Needs per-engagement namespace |
| L-TG-1 | Telegram 2FA approvals | `EXTENSION-PROPOSAL-VISION.md#L-TG-1` | done | `0e7d88e` | `go test ./...` | Live tap Confirm | Reboot, shutdown, unload_all, power off, wifi off |
| L-TG-2 | Pinned live status message | `EXTENSION-PROPOSAL-VISION.md#L-TG-2` | in-progress | — | — | Live pinned message | Deferred to live Telegram phase |
| WF1 | Fix router Wi-Fi `uci` rollback | `EXTENSION-PROPOSAL-VISION.md#WF1` | done | `0e7d88e` | `go test ./...` | Live `KEEP_WIFI=1` router | `runUCISteps` + `uci revert wireless` |
| WF2 | Delete `/wifi_connect` password msg | `EXTENSION-PROPOSAL-VISION.md#WF2` | done | `0e7d88e` | `go test ./...` | Live `deleteMessage` | `tgHandleWifiConnect` |
| WF3 | Router AP SSID/channel/client mgmt | `EXTENSION-PROPOSAL-VISION.md#WF3` | needs-hardware | — | — | Live `KEEP_WIFI=1` router | Requires OpenWrt Wi-Fi hardware |
| WF5 | USB ↔ Wi-Fi failover hysteresis | `EXTENSION-PROPOSAL-VISION.md#WF5` | done | `0e7d88e` | `TestTransportFailoverHysteresis` | Live USB unplug | 3-fail / 5-ok + 60s dwell + `/router/transport` |
| WF6 | Typed Tiiny Wi-Fi management | `EXTENSION-PROPOSAL-VISION.md#WF6` | needs-hardware | — | — | Live Tiiny Wi-Fi scan | Requires live `wifi.api.tiiny` |
| O1 | `goSafe` + HTTP panic recovery | `EXTENSION-PROPOSAL-VISION.md#O1` | done | `1fd82fa`, `97c11ca` | `TestPanicRecoveryBreakerAndNoClientCredLogin` | — | All goroutines routed via `goSafe` |
| O2 | Remove client-cred login + 401 refresh | `EXTENSION-PROPOSAL-VISION.md#O2` | done | `1fd82fa` | `TestPanicRecoveryBreakerAndNoClientCredLogin` | Live `401` refresh | `refreshTiinyAuthOn401` |
| O3 | Upstream circuit breakers | `EXTENSION-PROPOSAL-VISION.md#O3` | done | `1fd82fa` | `TestPanicRecoveryBreakerAndNoClientCredLogin` | — | `upstreamBreaker` |
| O4-O5 | Atomic state & crash forensics | `EXTENSION-PROPOSAL-VISION.md#O4` | done | `1fd82fa` | `go test ./...` | — | `bridge-state.json` + `/tmp/tiiny-bridge-crash.log` |
| P-DEV | `verify.sh`, CI, agent pointers | `EXTENSION-PROPOSAL-VISION.md#P-DEV` | done | `b98d448` | `scripts/verify.sh` | — | `verify.sh`, `CLAUDE.md`, `GEMINI.md` |
| Q1 | Smart routing `tiiny-auto` | `EXTENSION-PROPOSAL-VISION.md#Q1` | done | `b4c8582` | `TestQ1SmartRoutingAndHeader` | Live `tiiny-auto` | Tools/vision/length routing + `X-Tiiny-Served-By` |
| Q4 / X-JSON | `json_schema` validation & repair | `EXTENSION-PROPOSAL-VISION.md#Q4` | in-progress | — | — | — | Repair loop not wired yet |
| X-FIM | `/v1/fim/completions` endpoint | `EXTENSION-PROPOSAL-VISION.md#Q7` | done | `f788498` | `TestResearchFIMAndPWA` | Live FIM | `handleFIMCompletions` |
| R1 | Block `/webapp/9891/*` (`403`) | `EXTENSION-PROPOSAL-VISION.md#R1` | done | `d9a81c0` | `TestOpenWebUIPrivateAndCredRotation` | Live `:9891` `403` | `openwebui_private` |
| R2 | Bridge-owned OpenWebUI cred rotation | `EXTENSION-PROPOSAL-VISION.md#R2` | done | `d9a81c0`, `32479e1` | `TestOpenWebUIRotationWriteFailureAborts` | Live bootstrap rotation | Atomic `0600` + `fsync` before password update |
| R3 | OpenWebUI `ENABLE_SIGNUP=false` | `EXTENSION-PROPOSAL-VISION.md#R3` | done | `d9a81c0` | `TestOpenWebUIPrivateAndCredRotation` | Live admin config | `enforceOpenWebUILockdown` |
| R4 | Tiiny USB `/30` isolation check | `EXTENSION-PROPOSAL-VISION.md#R4` | done | `d9a81c0` | `sh -n scripts/preflight.sh` | Run `preflight.sh` | Documented in `preflight.sh` |
| R5 | `openwebui_auth_ok` in `/health` | `EXTENSION-PROPOSAL-VISION.md#R5` | done | `d9a81c0` | `go test ./...` | Live `/health` | Exposed in `/health` |
| R-RES | Deep research `/router/research` | `EXTENSION-PROPOSAL.md#R1` | done | `f788498` | `TestResearchFIMAndPWA` | Live `/router/research` | `research.go` + `/research` |
| T-AG-4 | MCP tools that save main-model tokens | `EXTENSION-PROPOSAL-VISION.md#T-AG-4` | done | `e213d3a` | `TestMCPLocalTokenSavingTools` | Live Claude Code `--mcp-stdio` | `local_*` tools, root allowlist, `CLAUDE.md` & `.claude/agents/local-reader.md` |
| T-AG-1 | Real Anthropic Messages adapter | `EXTENSION-PROPOSAL-VISION.md#T-AG-1` | done | `1077ba9` | `TestAnthropicMessagesAdapter` | Live Claude Code gateway test | `/anthropic/v1/messages`, `count_tokens`, `models`, SSE + context guard |
| T-AG-2 | Mode A launcher profile (`claude-tiiny`) | `EXTENSION-PROPOSAL-VISION.md#T-AG-2` | done | `a5d547c` | `TestClaudeModeAClientConfig` | Live `claude --settings` | `~/.claude/tiiny.json` profile, kill switches, unsupported notice |
| T-AG-5 | Other agentic program profiles | `EXTENSION-PROPOSAL-VISION.md#T-AG-5` | done | `e6723e8` | `TestAgentClientConfigProfiles` | Live agent CLI profiles | Codex, OpenCode, Aider, Cline, Continue, Zed, Copilot, Goose, Gemini/Cursor MCP |
| T-AG-6 | API keys separation & ephemeral tokens | `EXTENSION-PROPOSAL-VISION.md#T-AG-6` | done | `d51af62` | `TestAPIKeySeparationAndEphemeralToken` | Live `apiKeyHelper` | `x-api-key` + `Bearer`, `cli token --ttl`, upstream keys in `0600` secrets |
| T-AG-7 | Savings view & coding-agent test suite | `EXTENSION-PROPOSAL-VISION.md#T-AG-7` | done | `6ca88f4` | `TestTokenSavingsAndCodingAgentSuite` | Live `/stats` & Telegram digest | Local vs cloud tokens, cost avoided, `coding-agent` test suite |
| T-AG-3 | Hybrid router (local + Anthropic API key) | `EXTENSION-PROPOSAL-VISION.md#T-AG-3` | done | `3ae91af` | `TestHybridAnthropicRouter` | Live hybrid `/model` switch | `claude-*` passthrough with `ANTHROPIC_UPSTREAM_API_KEY` only (no OAuth proxy) |
| T-AG-8 | Agent setup docs, skills & safety notes | `EXTENSION-PROPOSAL-VISION.md#T-AG-8` | done | `e6fdfca` | `scripts/verify.sh` | — | `go-bridge/agents-setup.md`, `skills/*`, unsupported-by-Anthropic warning |
| U1 | Generic server-side agent loop | `EXTENSION-PROPOSAL-VISION.md#U1` | done | `3e84314` | `TestAgentRuntimeLoop` | Live `tiiny-agent` stream | Unified loop + SSE + injection guard; replaces `handleChatWithWebTools` |
| U2 | Agents as data (`/router/agents` + WebUI) | `EXTENSION-PROPOSAL-VISION.md#U2` | done | `5a5418e` | `TestAgentDefinitionsCRUD` | Live WebUI Agents tab | `/router/agents` CRUD, config export/import, WebUI Agents tab |
| U8 | Observability for agents | `EXTENSION-PROPOSAL-VISION.md#U8` | done | `d1b1e98` | `TestAgentTracesAndMetrics` | Live SSE run trace | Bounded traces, redacted args, Markdown/JSON export, replay, `/metrics` |
| U4 | Durable, long-running agent jobs | `EXTENSION-PROPOSAL-VISION.md#U4` | done | `364ad7d` | `TestAgentDurableJobsAndApprovals` | Live approval + resume | Step checkpoints, resume/cancel, L-TG-1 approval gate, NPU priority |
| U3 | Agent triggers (cron, webhook, TG, events) | `EXTENSION-PROPOSAL-VISION.md#U3` | done | `3c51fc2` | `TestAgentTriggers` | Live webhook/cron trigger | Schedule, `POST /router/agents/<name>/run`, Telegram, events, MCP |
| U7 | Built-in agents | `EXTENSION-PROPOSAL-VISION.md#U7` | done | `857bf59` | `TestBuiltinAgents` | Live built-in agent runs | `research`, `ops`, `briefing`, `model-scout`, `inbox`, `code-review`, `security-triage`, `telegram-assistant`, `web` |
| U6 | Tools agents can use | `EXTENSION-PROPOSAL-VISION.md#U6` | done | `97c5e80` | `TestAgentExternalToolsAndRunner` | Live `tiiny-bridge runner` | Bridge tools, external MCP, SSRF-safe HTTP allowlist, opt-in PC runner |
| U5 | Multi-agent patterns | `EXTENSION-PROPOSAL-VISION.md#U5` | done | `7db2c85` | `TestMultiAgentPatterns` | Live planner->worker->reviewer | Planner->workers->reviewer, optional hybrid planner, opt-in debate |
| U9 | Agent interoperability | `EXTENSION-PROPOSAL-VISION.md#U9` | done | `1c32eb1` | `TestAgentInterop` | Live A2A / MCP resources | Responses built-in tools, MCP resources/prompts, A2A card, Tiiny store inventory |
| U10 | Safety rules for the runtime | `EXTENSION-PROPOSAL-VISION.md#U10` | done | `U10` | `TestAgentSafetyRules` | Live `X-EGRESS: local` test | Default-deny tools, recursion depth, `egress: local`, secret redaction |
