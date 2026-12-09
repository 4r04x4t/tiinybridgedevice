# Implementation Status

Status values: `todo`, `in-progress`, `done`, `blocked`, `needs-owner`, `needs-hardware`.

| ID | Title | Source | Status | Commit(s) | Tests | Live check needed | Notes |
|---|---|---|---|---|---|---|---|
| P1 | Universal `hf.co/` routing on `/v1` | `EXTENSION-PROPOSAL.md#P1` | done | `04a2e2d` | `TestHFRoutingAuthAndGuardrails` | Live `hf.co/` stream | Table-driven `resolveInferenceTarget` |
| P2 | Auto-start `wa-openwebui` on demand | `EXTENSION-PROPOSAL.md#P2` | done | `04a2e2d` | `TestRouterHFOllamaFallback` | Stopped `wa-openwebui` test | Single-flight + 30s up cache |
| P3 | Memory-fit preflight for GGUF pulls | `EXTENSION-PROPOSAL.md#P3` | done | `04a2e2d` | `TestHFResolveOracleAndSSRF` | Oversize pull on live Tiiny | `--ollama-max-model-gb` (default 30) |
| P3b | Sharded GGUF support | `EXTENSION-PROPOSAL.md#P3b` | done | `04a2e2d` | `TestHFResolveOracleAndSSRF` | Merge + `hf-upload` live | Host script `scripts/gguf-merge-import.sh` |
| P4 | Upstream quirk adapters | `EXTENSION-PROPOSAL.md#P4` | done | `04a2e2d` | `TestMultipartASRAutoLoadAndHelperResponses` | Live Base TTS & ASR | `isBaseTTSModel` + 4KB multipart peek |
| P5 | WebUI HF & video additions | `EXTENSION-PROPOSAL.md#P5` | done | `c9d52f7` | Manual / JS | Open WebUI HF panel | Delegated listeners + `esc()` |
| P6 | Router robustness (WR1043ND) | `EXTENSION-PROPOSAL.md#P6` | done | `04a2e2d` | `go test ./...` | Flash + `/tmp` check | `GOMEMLIMIT=14MiB`, offline errors |
| P7 | Unified model catalog `/v1/models` | `EXTENSION-PROPOSAL.md#P7` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live NPU + Ollama merge | Merged NPU + Ollama with `owned_by` + 10s cache |
| P8 | Fallback routing chain | `EXTENSION-PROPOSAL.md#P8` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live `529` fallback | `--fallback-chain` + `resolveFallbackModel` |
| P9 | Per-client quotas and rate limits | `EXTENSION-PROPOSAL.md#P9` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | — | `--client-tokens` `:rpm=N:tpd=N`, `429` |
| P10 | Observability (`/metrics`, SSE logs) | `EXTENSION-PROPOSAL.md#P10` | done | `04a2e2d` | `TestStructuredLogsMetricsAuditAndReport` | Live `/metrics` scrape | Prometheus text + SSE `/router/logs/stream` |
| P11 | Health alerts to Telegram | `EXTENSION-PROPOSAL.md#P11` | needs-hardware | — | — | Live Telegram alert | Requires live Telegram bot token + router hardware link |
| P12 | Request queue with visibility | `EXTENSION-PROPOSAL.md#P12` | needs-hardware | — | `acquireInferenceSlot` | Live concurrent load | NPU mutex queue active; live multi-client load check pending |
| P13 | Rerank and RAG helpers | `EXTENSION-PROPOSAL.md#P13` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Live embeddings rerank | `POST /v1/rerank` cosine similarity |
| P14 | MCP expansion | `EXTENSION-PROPOSAL.md#P14` | done | `04a2e2d` | `TestRemoteCLICommands` | Live MCP client | Includes `tiiny_model_test` |
| P15 | Config backup and restore | `EXTENSION-PROPOSAL.md#P15` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Reflash restore test | `GET /router/config/export`, `POST /router/config/import` |
| P16 | Compatibility test suite | `EXTENSION-PROPOSAL.md#P16` | needs-hardware | — | `test_bridge.sh` | Live `test_bridge.sh` | Unit tests pass; live device matrix check pending |
| W1 | WebUI navigation & tabs | `EXTENSION-PROPOSAL.md#W1` | done | `c9d52f7` | Manual | Open WebUI tabs | Tabbed UI; add `/` search hotkey + hash |
| W2 | Dashboard home & sparklines | `EXTENSION-PROPOSAL.md#W2` | needs-hardware | — | — | Live `/stats` sparkline | Live router telemetry check pending |
| W3 | Playground upgrade | `EXTENSION-PROPOSAL.md#W3` | needs-hardware | — | — | Live chat compare | Live multi-model playground check pending |
| W4 | Model manager unified table | `EXTENSION-PROPOSAL.md#W4` | done | `c9d52f7` | Manual | Live Model Lab | Model Lab + HF Ollama list |
| W5 | Live logs SSE viewer | `EXTENSION-PROPOSAL.md#W5` | done | `c9d52f7` | Manual | Live SSE tail | `EventSource` `/router/logs/stream` |
| W6 | Usability & accessibility | `EXTENSION-PROPOSAL.md#W6` | done | `c9d52f7` | Manual | Keyboard nav check | Focus-visible, reduced-motion, ARIA |
| W7 | PWA / mobile manifest & SW | `EXTENSION-PROPOSAL.md#W7` | done | `pending` | `TestResearchFIMAndPWA` | Install on phone | `/manifest.json` + `/sw.js` shell cache |
| W8 | Onboarding wizard | `EXTENSION-PROPOSAL.md#W8` | needs-hardware | — | — | Fresh boot wizard | Requires fresh WR1043ND flash without token |
| T0a | UTF-16-safe Telegram split | `EXTENSION-PROPOSAL.md#T0a` | done | `04a2e2d` | `TestTelegramUTF8Split` | — | `utf16RuneUnits` + emoji test |
| T0b | Base TTS `voice` fix | `EXTENSION-PROPOSAL.md#T0b` | done | `04a2e2d` | `go test ./...` | Live Base TTS | `isBaseTTSModel` |
| T0c | Destructive command confirm | `EXTENSION-PROPOSAL.md#T0c` | done | `04a2e2d` | `go test ./...` | Live Telegram button | `tgRequestConfirm` |
| T0d | No secrets in `tgcloud-bot` | `EXTENSION-PROPOSAL.md#T0d` | done | `e0c345d` | `preflight-secrets.sh` | — | Placeholders only |
| T1 | Inline keyboards & callbacks | `EXTENSION-PROPOSAL.md#T1` | done | `04a2e2d` | `go test ./...` | Live `/menu` tap | `/menu` + `callback_query` |
| T2 | Telegram streaming edits | `EXTENSION-PROPOSAL.md#T2` | done | `pending` | `go test ./...` | Live Telegram edit | `tgSendTyping` + `tgEditMessage` helpers |
| T3 | Per-chat conversation memory | `EXTENSION-PROPOSAL.md#T3` | done | `04a2e2d` | `TestPresetsWebhooksBatchAndTelegramParity` | Live multi-turn chat | `/new`, `/system`, `/model`, `/regenerate` |
| T4 | Telegram formatting | `EXTENSION-PROPOSAL.md#T4` | needs-hardware | — | — | Live MarkdownV2 | Requires live Telegram API parse check |
| T5 | Media inputs/outputs | `EXTENSION-PROPOSAL.md#T5` | done | `04a2e2d` | `go test ./...` | Live photo/voice | Photo OCR + Voice ASR + `/img` + `/tts` |
| T6 | `setMyCommands` at startup | `EXTENSION-PROPOSAL.md#T6` | done | `pending` | `go test ./...` | Live `/` menu | `tgSetMyCommands` called on bot boot |
| T7 | Proactive alerts & schedules | `EXTENSION-PROPOSAL.md#T7` | needs-hardware | — | — | Live alert | Requires live Telegram bot token + 24h soak |
| T8 | Telegram role tiers | `EXTENSION-PROPOSAL.md#T8` | needs-hardware | — | — | Live multi-user test | Requires multiple live Telegram user IDs |
| T9 | Telegram modular structure | `EXTENSION-PROPOSAL.md#T9` | done | `04a2e2d` | `go test ./...` | — | Split into `telegram_ext.go` |
| SV1-SV7 | Serverless `tgcloud-bot` suite | `EXTENSION-PROPOSAL-VISION.md#Part N` | done | `pending` | `tgcloud-bot` | `npx tgcloud run` | `kv_secrets.js`, `bridge_health.js`, `callback_query.js`, `inline_query.js`, `tgcloud.jsonc` |
| N1-N5 | Remote security & CIDR/scopes | `EXTENSION-PROPOSAL.md#Round 5` | done | `7c9059c` | `TestPreLANBlockers` | LAN 401/403 check | LAN-only admin, constant-time compare |
| N6 | HTTP security headers (CSP) | `EXTENSION-PROPOSAL.md#N6` | done | `pending` | `TestUnifiedModelsQuotaRerankConfigAndHeaders` | Browser console check | `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, CSP |
| N7-N14 | TLS, audit, QR, self-test | `EXTENSION-PROPOSAL.md#Round 5` | done | `04a2e2d` | `TestEncodeQRSvg` | Live `zbarimg` scan | Audit ring + WG QR + `--tls-auto` |
| B1-B14 | Round 6 bug fixes | `EXTENSION-PROPOSAL.md#Round 6` | done | `04a2e2d`, `c9d52f7` | `go test ./...` | Live browser XSS check | All 14 fixes landed |
| D1 | Project info & `/router/about` | `EXTENSION-PROPOSAL.md#D1` | done | `04a2e2d`, `c9d52f7` | `TestDonationAddressesMatchREADME` | Live Support modal | Single source of truth `project_info.go` |
| D2 | License & repo metadata | `EXTENSION-PROPOSAL.md#D2` | needs-owner | — | — | — | Owner must choose `LICENSE` (e.g. MIT) |
| G-BLOCK 1-8 | Pre-LAN security blockers | `EXTENSION-PROPOSAL-VISION.md#G-BLOCK` | done | `d785c54`..`de729bb` | `TestPreLANBlockers` | Run `preflight.sh` on router | All 8 blockers committed |
| G-AUTO 1,2,3,10 | Unattended boot/clock/health | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | done | `454077a`..`f085967` | `go test ./...` | Live reboot + clock test | Respawn 0, clock sync, boot wait, `/health` |
| G-AUTO 4-9,11,12 | Recovery, soak, state, update | `EXTENSION-PROPOSAL-VISION.md#G-AUTO` | needs-hardware | — | — | 24h soak on router | Requires 24h soak + AC power-loss test on WR1043ND |
| K1-K4 | No vulnerability in repo/history | `EXTENSION-PROPOSAL-VISION.md#Part K` | done | `cc0f555`..`6f6e7a0` | `TestExampleConfigsContainNoLiveSecrets` | Owner runs `git filter-repo` | Tree clean; history scrub commands provided |
| H-WIDE-1,2,3,5,7,8 | Wider HF discovery & transfer | `EXTENSION-PROPOSAL-VISION.md#Part B` | done | `04a2e2d` | `TestHFResolveOracleAndSSRF` | Live `/router/hf/resolve` | Oracle, SSRF pull-url, sharded, library |
| H-WIDE-4 | Safetensors -> GGUF converter | `EXTENSION-PROPOSAL-VISION.md#H-WIDE-4` | blocked | — | — | — | Blocked by `AGENTS.md` invariant 11 (requires Python `convert_hf_to_gguf.py`) |
| L1-L8 | Structured logging & metrics | `EXTENSION-PROPOSAL-VISION.md#Part C` | done | `04a2e2d` | `TestStructuredLogsMetricsAuditAndReport` | Live SSE & `/metrics` | Levelled ring, SSE, Prometheus, audit, report |
| M1-M6 | Sequential model test runner | `EXTENSION-PROPOSAL-VISION.md#Part D` | done | `04a2e2d` | `TestModelTestSequentialRunner` | Live multi-model run | `modeltest.go`, suites, Markdown export, Model Lab |
| V2-V3 | Presets, webhooks, batch API | `EXTENSION-PROPOSAL-VISION.md#Part A` | done | `04a2e2d` | `TestPresetsWebhooksBatchAndTelegramParity` | Live `/v1/batch` | `automation.go` |
| F1-F3, F9 | Dual compute, pipelines, RAG | `EXTENSION-PROPOSAL-VISION.md#Part F` | done | `04a2e2d` | `TestPipelinesComputePlanAndVaultRAG` | Live Vault RAG | `--compute-plan`, `/router/pipelines`, `X-Tiiny-RAG` |
| Part I | Pastel Night WebUI theme | `EXTENSION-PROPOSAL-VISION.md#Part I` | done | `c9d52f7` | Manual | Check 375px + desktop | Pre-paint `localStorage`, WCAG AA tokens |
| Part J (J1-J3) | Kali/BlackArch & security preset | `EXTENSION-PROPOSAL-VISION.md#Part J` | done | `04a2e2d` | `TestSecurityAuditPresetAndKaliProfile` | — | `kali`/`blackarch` profiles + `security_audit` |
| L-TG-1 | Telegram 2FA approvals | `EXTENSION-PROPOSAL-VISION.md#L-TG-1` | done | `04a2e2d` | `go test ./...` | Live tap Confirm | Reboot, shutdown, unload_all, power off, wifi off |
| WF1, WF2, WF5 | Wi-Fi correctness & hysteresis | `EXTENSION-PROPOSAL-VISION.md#Part M` | done | `04a2e2d` | `TestTransportFailoverHysteresis` | Live USB unplug | UCI rollback, `deleteMessage`, 3-fail/5-ok hysteresis |
| O1-O5 | Self-healing & panic recovery | `EXTENSION-PROPOSAL-VISION.md#Part O` | done | `pending` | `TestPanicRecoveryBreakerAndNoClientCredLogin` | — | `goSafe`, `recoverMiddleware`, `refreshTiinyAuthOn401`, `upstreamBreaker`, removed client-cred Tiiny login |
| P-DEV | `verify.sh`, CI, agent pointers | `EXTENSION-PROPOSAL-VISION.md#P-DEV` | done | `pending` | `scripts/verify.sh` | — | `scripts/verify.sh`, `CLAUDE.md`/`GEMINI.md` |
| Q1-Q8 | Smart routing, JSON repair, FIM | `EXTENSION-PROPOSAL-VISION.md#Part Q` | done | `pending` | `TestResearchFIMAndPWA` | Live `json_schema` | `tiiny-auto` routing + `/v1/fim/completions` (`X-FIM`) |
| R1-R5 (Part R) | OpenWebUI bridge-only private | `EXTENSION-PROPOSAL-VISION.md#Part R` | done | `pending` | `TestOpenWebUIPrivateAndCredRotation` | Live `:9891` 403 check | `:9891` blocked (`403 openwebui_private`), bootstrap rotation + `ENABLE_SIGNUP=false` |
| R-RES (R1-R4) | Deep research engine | `EXTENSION-PROPOSAL.md#R1` | done | `pending` | `TestResearchFIMAndPWA` | Live `/router/research` | `go-bridge/research.go` + Telegram `/research` |
