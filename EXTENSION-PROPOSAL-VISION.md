# Extension Proposal — Beyond the Official Tiiny Client + Wider HuggingFace Access

Companion to `EXTENSION-PROPOSAL.md`. Same rules apply (`AGENTS.md`: stdlib-only Go, no `Client.Timeout` on streaming, stream uploads, OpenAI error shape, English docs, bounded router RAM, `CHANGELOG.md`). This file is **separate on purpose**: another coding LLM is already working in `EXTENSION-PROPOSAL.md` and the `go-bridge/*.go` tree — do not duplicate IDs, and rebase these onto whatever lands there.

Grounded in `go-bridge/tiiny-discovery.md` and `go-bridge/tiinyos-compatibility.md`.

---

## Part A — What the bridge can do that the official client cannot

The official TiinyOS desktop app is **Windows/macOS only**, single-user, LAN-bound, GUI-only, and limited to the device's published capabilities. The bridge already surpasses it (Linux, headless/CLI, Telegram, MCP, OpenAI/Anthropic/Ollama APIs, WireGuard/Tailscale, web tools, HF-GGUF fallback). Turn that lead into deliberate product features:

### V1 — "Everywhere" access (the official app's biggest gap)
- **Any OS / any client:** position the bridge as the layer that lets *any* OpenAI/Anthropic/Ollama client (not just the macOS/Windows app) talk to Tiiny: Linux, Android (via Termux or any OpenAI chat app pointed at the bridge), iOS Shortcuts, Raspberry Pi, CI runners.
- **Remote by default:** the official app only discovers on LAN. The bridge already adds WireGuard/Tailscale/HTTPS (see `EXTENSION-PROPOSAL.md` Round 5). Make the headline feature "use your Tiiny from anywhere, securely", with the setup wizard (N10) as the on-ramp.
- **Multi-user / multi-tenant:** scoped tokens (N2) + per-user quotas (P9) give a household or team shared access with isolation the single-user app cannot. Add per-token model allowlists (e.g. a guest token only reaches one small model).

### V2 — Automation surface the GUI app has no equivalent for
- **MCP server (already present, expand per P14):** makes Tiiny a tool provider for Claude Code / Cursor / Antigravity. The official app cannot be an agent backend at all.
- **Webhooks / events:** `POST`-to-URL on events (model loaded, import done, device up/down, quota hit). Lets Tiiny drive home automation, dashboards, or CI.
- **Scheduled jobs:** a cron-like runner (`--jobs jobs.json`) for "warm up model X at 08:00", "nightly re-embed the Vault", "pull this HF model weekly". Bounded, one job at a time, reuses the P12 queue.
- **Batch API:** `POST /v1/batch` accepting a JSONL of requests, processed through the NPU queue with a downloadable JSONL result — unattended bulk jobs the GUI can't do.

### V3 — Capabilities the app hides or doesn't expose
- **Unified model catalog (P7)** across NPU + Ollama + imported, with RAM-fit and benchmark data — the app only shows the store.
- **Raw device control-plane:** the app wraps `/api/v1/*`; the bridge can expose power, Wi-Fi, apps, storage, NPU telemetry, factory tools (behind admin scope) in one WebUI/CLI/Telegram surface, cross-platform.
- **Observability (P10):** metrics, audit log, disconnect analytics — the app shows none of this.
- **Local "deep research" (R-series)** and **web tools** — an agentic capability layered on top of the device's plain chat.
- **Prompt/model presets library:** named presets (system prompt + model + params) shared across all clients via `/router/presets`, exported into client configs. The app has no notion of reusable presets across tools.

### V4 — Data ownership and portability
- **Conversation store (opt-in):** keep chat history server-side (bounded, on the host or tgcloud DB, not the 24 MB router) with export to Markdown/JSON. The app's history is trapped on one machine.
- **Config backup/restore (P15)** and **model manifest export** (a JSON listing which HF models + quants are installed, so a device can be rebuilt or cloned).

> These are **product-positioning** items; most map to IDs already in `EXTENSION-PROPOSAL.md`. The new ones here are V2 (webhooks, scheduled jobs, batch) and V3's presets library — add them there as P-series when the other LLM is ready.

---

## Part B — Widen HuggingFace download/run far beyond the native importer

### Current reality (verified, `tiiny-discovery.md`)
Two paths exist, both narrow:
1. **Native importer** (`/api/v1/models/import`, facade `/router/hf/import*`): runs on the NPU, but strictly whitelisted to 6 toolkit base models (`qwen3.6-35b-a3b`, `qwen3.5-9b`, `qwen3-4b-instruct-2507`, `Z-Image-Turbo`, `FLUX.2-klein-4B`, `ERNIE-Image-Turbo`). Anything else → `HF_BASE_MODEL_UNSUPPORTED` / `MODEL_ARCHITECTURE_UNSUPPORTED`, and `toolkit_id`/`force` cannot override it.
2. **Ollama/OpenWebUI sidecar** (`:9891`, `hf.co/` pulls): runs any GGUF on CPU + host RAM (~30 GB ceiling), but rejects **sharded** GGUF repos and single files only.

The goal: make the bridge the place where **almost any HF model** can be made runnable on Tiiny, by widening both paths and adding new ones.

### H-WIDE-1 — HF discovery and compatibility oracle
Before downloading, tell the user exactly what will happen.
- `POST /router/hf/resolve {repo}` → inspects the HF repo via the public API (`/api/models/{repo}` + `/tree`): detects format (safetensors / GGUF / GGUF-sharded / MLX / AWQ / GPTQ / ComfyUI), architecture (`config.json` `architectures`), param count, available quants and their byte sizes, and license/gated status.
- Returns a verdict per runtime: **native-importable** (base matches a toolkit), **Ollama-runnable** (single GGUF, fits host RAM), **needs-merge** (sharded), **needs-conversion** (safetensors → GGUF), or **unsupported, why**.
- Cache results. This is the brain the WebUI/Telegram/CLI all call before any pull. It turns today's trial-and-error 400s into an upfront answer.

### H-WIDE-2 — Toolkit-aware native import matcher
Make the native (NPU) path reach more models without bypassing the device's validation (which is not bypassable, per discovery).
- Maintain a live map of the 6 toolkit base models ↔ their HF base repos and versions.
- Given a target repo, detect its `base_model` from the HF card metadata (`base_model:` field / config) and, when it matches a toolkit, auto-fill `toolkit_id` and, if needed, trigger the documented **base refresh** sequence (delete/re-download the matching toolkit base, then import — the `CONVERTER_BASE_MODEL_VERSION_MISMATCH` workflow in `EXTENSION-PROPOSAL.md` P-series item 3).
- Surface a "compatible uncensored/abliterated variants" helper: given a toolkit, list known-good HF repos (seed from the discovery doc's verified matrix), so users find a safetensors variant whose base matches a toolkit instead of fighting GGUF.
- **Never** claim unsupported models work; relay the exact device reason.

### H-WIDE-3 — Sharded GGUF merge + register (expands P3b)
Already proposed as P3b; widen it:
- Auto-group shards, merge with `llama-gguf-split --merge` **on the host/container** (never the router), register via `ollama create`.
- Support repos that ship only sharded GGUFs (the common large-model case) and repos with multiple quants (let the user pick the quant that fits host RAM, chosen with H-WIDE-1's size data).
- Progress + cleanup as in P3b.

### H-WIDE-4 — On-host safetensors → GGUF conversion pipeline
The biggest widening: models with no GGUF at all.
- A documented + optionally bridge-orchestrated pipeline that, **on the Tiiny host container or a user PC** (not the router): downloads safetensors, converts it to GGUF and quantizes it, then runs `ollama create`. **Python is forbidden (AGENTS.md invariant 11), and llama.cpp's converter (`convert_hf_to_gguf.py`) is Python, so it must not be used.** Only allowed paths: a non-Python converter (a Go implementation, or a compiled binary if one exists for the architecture), or skipping conversion and pointing the user to an existing GGUF repo of the same model found via H-WIDE-1. If neither exists, mark this item blocked and report it; do not fall back to Python.
- The bridge orchestrates and reports (job store, SSE progress); heavy work runs where there is RAM/CPU. Provide `scripts/hf-safetensors-to-gguf.sh` as the fallback when no in-container exec API is available.
- Gate by architecture support (llama.cpp supports many but not all, e.g. `Qwen3NextForCausalLM` may fail — detect and say so via H-WIDE-1).

### H-WIDE-5 — Direct GGUF upload / URL / local path (no HF account friction)
- **Upload** (expands `cli.go` `hf-upload` / E1): streamed GGUF blob upload + `ollama create`, with WebUI drag-and-drop and Telegram document upload. Lets users run a GGUF they built or downloaded elsewhere (merged shards, private conversions) without HF at all.
- **Arbitrary URL pull:** `POST /router/hf/ollama/pull-url {url}` for a direct `.gguf` link (any host, not only `hf.co/`), streamed through to the container, with the SSRF allowlist (R1 safety) and host-RAM preflight.
- **Gated/private repos:** pass the user's `hf_token` through to both the native importer and the Ollama pull (store it per the N3 secret rules, never log it), so gated models (Llama, etc.) and private repos work.

### H-WIDE-6 — Alternative runtimes inside the OpenWebUI container
Discovery shows the container is `aarch64`, ~313 GiB free, has curl/tar, and you can install runtimes (Go or compiled binaries only, never Python, AGENTS.md invariant 11) in it (Ollama was installed this way).
- Document/support running **llama.cpp server** directly (for GGUF features Ollama lacks: draft-model speculative decoding, specific sampler settings, grammar/GBNF).
- Explore **MLX** or NPU-accelerated runtimes if the hardware exposes them, as a future path to use the 48 GB NPU for non-native models (research item — verify feasibility; do not promise it).
- Keep each runtime behind a `runtime=` selector in the pull/chat API so clients choose NPU-native vs Ollama vs llama.cpp.

### H-WIDE-7 — Model library management
- `GET /router/models/library`: everything installed across all runtimes with source repo, quant, size, RAM-fit, last used, tokens/s benchmark.
- Delete, pin, set keep-alive, and **storage budget** warnings (the container has the space; the host RAM is the limit for running).
- **One-click "install recommended set":** a curated list (from the verified matrix) of models known to run on Tiiny, sized for the 30 GB host-RAM ceiling, each with its runtime path.

### H-WIDE-8 — Search across sources
- Extend `/router/hf/search` to filter by "runnable on Tiiny" using H-WIDE-1 (format + size + architecture), so search results are pre-qualified.
- Optional secondary sources: Ollama library (`ollama.com` tags) and a user-provided mirror, behind flags, for offline/firewalled setups.

### Safety and invariants for all H-WIDE items
- Never buffer model blobs in router RAM; stream everything, do heavy work on host/container.
- Host-RAM preflight (≤ ~30 GB) before any run; sharded/converted sizes summed.
- SSRF allowlist on any URL fetch; `hf_token` handled as a secret.
- Always report the device's exact unsupported reason; never fake success.
- Each item: `httptest` fakes for the HF API and the container, plus a manual live-test entry in `tiiny-discovery.md`.

---

## Suggested integration into the main plan
Fold into `EXTENSION-PROPOSAL.md` after P1–P6 and the Round 6 bug fixes, in this order:
**H-WIDE-1** (oracle — everything else depends on it) → **H-WIDE-5** (upload/URL/token — quick wins) → **H-WIDE-3** (sharded merge, = P3b) → **H-WIDE-2** (native matcher) → **H-WIDE-7** (library) → **H-WIDE-8** (search) → **H-WIDE-4** (conversion — heaviest) → **H-WIDE-6** (runtimes — research first).
Product items V2 (webhooks/jobs/batch) and V3 presets slot in as new P-series once the other LLM's current slice lands.

---

## Part C — Expanding the logging capabilities

Current state (verified): logging is a single in-RAM ring buffer of **150 plain-text lines** (`logbuf.go`, `globalLogBuf`), written via `log.SetOutput(MultiWriter(stderr, buf))`, read by polling `GET /router/logs`, filtered client-side in the WebUI. The in-progress work added `logDisconnect` / `classifyDisconnectReason`. That is enough to eyeball recent activity but loses everything on restart, can't be queried, and has no levels. Widen it in layers — all bounded for the 24 MB router.

### L1 — Structured, levelled logging (foundation)
- Introduce a tiny stdlib logger (wrap `log` or use `log/slog`, which is stdlib since Go 1.21) emitting **both** human text to stderr and a structured record to the ring buffer: `ts`, `level` (debug/info/warn/error), `event` (e.g. `inference`, `import`, `disconnect`, `admin`, `auth`), `client`, `route`, `status`, `latency_ms`, `model`, `msg`, plus event-specific fields.
- Keep lines parseable: store the struct, render text for the current WebUI, expose JSON for new consumers.
- `--log-level` flag and a runtime `POST /router/logs/level`. Default `info`; `debug` only when asked (it is verbose on a slow router).
- One `logEvent(level, event, fields...)` helper used everywhere, replacing ad-hoc `log.Printf` (keeps AGENTS.md §3.3, no duplication).

### L2 — Query, filter, and stream (replaces polling)
- `GET /router/logs?level=&event=&client=&since=&contains=&limit=&format=json|text`: server-side filtering so the slow router doesn't ship 150 lines for the WebUI to grep.
- `GET /router/logs/stream` **SSE** live tail (ties to `EXTENSION-PROPOSAL.md` P10/W5): the WebUI, `tiiny-bridge cli logs --follow`, and Telegram can all subscribe. No client timeout on this handler.
- Bigger bounded ring (configurable `--log-lines`, default e.g. 500) with a **hard byte cap** too, so huge lines can't blow RAM.

### L3 — Persistence without killing flash
The router's `/tmp` is tmpfs (RAM) and flash has limited write endurance (discovery doc). So:
- **Off-box by default:** `--log-forward` to a syslog server (RFC 5424 over UDP/TCP, stdlib `net`), or a generic HTTP sink (`POST` NDJSON batches to a URL), or the Tiiny host container (313 GiB free) rather than the router flash. Batch + backpressure; drop-oldest when the sink is down, never block inference.
- **Optional rotating file** (`--log-file` + `--log-max-bytes` + keep N) for devices with real storage (Pi/PC builds), off by default on OpenWrt.
- Flush the ring buffer to the sink/host on shutdown and on `SIGHUP`.

### L4 — Metrics and counters (lightweight, always-on)
- In-memory counters derived from `logEvent`: requests by route/status/client, errors by type, disconnects by reason/stage (L1 fields feed this), tokens in/out, upstream failovers, queue depth high-water, import outcomes. Bounded cardinality (cap distinct label combos).
- Expose as `/metrics` (Prometheus text, no deps — same as P10) **and** a compact `/router/stats/summary` JSON for the dashboard sparklines (W2). No per-request storage; just aggregates.

### L5 — Audit trail (security-relevant, separate stream)
- A separate bounded ring (and preferably forwarded off-box) for **admin/auth** events: login, token use (by token *name*, never the secret), scope denials, config/VPN/Wi-Fi/power/flash/factory-reset, HF deletes. Fields: `ts`, `actor` (token name), `ip`, `action`, `result`, `reason`.
- Redact secrets and prompt contents by default; `--audit-prompts` opt-in with a privacy warning. Ties to N8 and the N4 lockout alerts.

### L6 — Request correlation and tracing
- Generate a short `request_id` per request, put it in the response header (`X-Tiiny-Request-Id`) and in every log line for that request (queue wait → upstream → SSE → disconnect). Makes "why did *this* call fail" answerable across stages.
- Optional timing breakdown per request at `debug`: queue_ms, upstream_connect_ms, ttfb_ms, total_ms (feeds disconnect analytics E3).
- Accept an inbound `X-Request-Id` from a trusted proxy (N5) to chain with upstream tunnels.

### L7 — Alerting and self-diagnosis hooks
- Threshold rules on the counters (L4): error rate, repeated auth failures, repeated `upstream_timeout`/`openwebui_unreachable`, disk/RAM pressure → fire the P11/T7 Telegram alert and set a health flag in `/health`.
- `GET /router/logs/report` bundles recent logs + metrics + device/version + config (secrets redacted) into one downloadable diagnostic for bug reports (the official app has no equivalent). The Telegram `/selftest` and the planned `cli doctor` reuse it.
- Rate-limit alerts; never alert-storm on a flapping link.

### L8 — WebUI and surfaces (apply `modern-web-guidance` first, AGENTS.md §3.1)
- Log viewer upgrade (W5): level/event/client filters, text search, live tail toggle (SSE), pause, colourised levels, copy/download, and a request-id drill-down. Searches: `"log viewer"`, `"server sent events"`, `"virtualized list"` (so 500+ lines stay smooth on the slow client).
- Dashboard tiles from L4 (W2); a dedicated "Diagnostics" panel with the L7 report button.
- Telegram: `/logs [level] [filter]`, `/errors` (last N errors), `/report` (sends the L7 bundle as a document).
- CLI: `tiiny-bridge cli logs --follow --level=error --event=inference`.

### Invariants for all L items
- Everything bounded (ring size + byte cap + label cardinality); forwarding is batched and non-blocking; a dead sink never stalls inference.
- No secrets or (by default) prompt contents in any log or forwarded record.
- SSE/forward handlers never set `Client.Timeout`.
- `httptest` fakes for the syslog/HTTP sink; a unit test that a full ring never exceeds its byte cap.

### Suggested order
L1 (foundation) → L2 (query + SSE) → L4 (counters/metrics) → L6 (request-id) → L8 (surfaces) → L5 (audit) → L3 (off-box persistence) → L7 (alerts/report). L4/L5/L7 overlap with `EXTENSION-PROPOSAL.md` P10/N8/P11 — implement once, shared.

---

## Part D — Sequential / batch model testing (test models one after another)

Today testing a model is manual and one-at-a-time: load it, send a `/v1/chat/completions` (or WebUI Quick Chat / Telegram `/ask`), eyeball the answer, repeat. The discovery doc's "multi-model test matrix" was built by hand. Automate it: **a test runner that walks a list of models in sequence** (the NPU runs one model at a time, and host RAM caps GGUF, so sequential — not parallel — is the correct and safe design).

### M1 — Sequential model test runner (`go-bridge/modeltest.go`)
- `POST /router/modeltest {models:[], prompts:[], runtime?, params?, timeout_per?}` → `{run_id}`; `GET /router/modeltest/{run_id}` (status + results), `GET .../events` (SSE progress), `DELETE` to cancel.
- For each model, in order: load (native `ensureModelRunning` or Ollama), run every prompt, record result, then **unload before the next** (so the 30 GB host-RAM / single-NPU limit is never exceeded). One run at a time via the P12 queue.
- `models` may be explicit, `"all"` (unified catalog P7), `"npu"`, `"ollama"`, or a glob (`hf.co/*`). Skip models that fail the H-WIDE-1 RAM-fit check and record *why* (no OOM).

### M2 — What it measures per (model × prompt)
- **Performance:** time-to-first-token, tokens/sec, total latency, prompt/completion tokens, peak RAM if observable.
- **Outcome:** HTTP status, finish reason, truncation, error (normalized), whether it loaded at all.
- **Quality (optional, opt-in):**
  - deterministic checks per prompt: expected substring / regex / JSON-schema-valid / numeric answer — pass/fail without a judge.
  - optional **LLM-as-judge**: score answers with another local model (or the same one), clearly labelled as subjective; never the default.
- Store results in a bounded run store (last N runs, LRU; offload big runs to the host/tgcloud DB, not router flash).

### M3 — Test suites and presets
- `testdata/modeltest/*.json`: reusable prompt suites — `smoke` (1 prompt, "are you alive"), `coding`, `reasoning`, `multilingual` (include Hungarian — ties to the UTF-8 fixes), `tools` (tool-calling round trip), `vision`/`ocr`, `long-context`. Shipped suites + user-added.
- A suite entry: prompt, params, and optional expectation (M2). Reuse the R3 eval format so research and model-testing share one harness.
- Presets (V3): a run can pin system prompt + params so comparisons are fair.

### M4 — Comparison and reporting
- **Leaderboard view:** a table across models × metrics (tokens/s, TTFT, pass-rate), sortable, with the best per column highlighted — the artifact the discovery matrix is today, generated automatically.
- Export the run as Markdown (drop straight into `tiiny-discovery.md`) and JSON/CSV.
- **Regression mode:** re-run a saved suite and diff against a previous run (speed delta, newly failing prompts) — catches a model/firmware/quant regression.
- Per-model benchmark feeds the model library (H-WIDE-7) and the dashboard (W2): show tokens/s and RAM-fit next to each installed model.

### M5 — Surfaces
- **WebUI "Model Lab" tab** (apply `modern-web-guidance` first — searches: `"responsive data table"`, `"progress indicator"`, `"server sent events"`): pick models + suite, watch live progress (current model, prompt i/n), see the leaderboard fill in, export. Side-by-side two-model compare for a single prompt (the W3 playground compare, driven by the runner).
- **Telegram:** `/benchmark [suite] [models]` → progress edits → leaderboard as a message + Markdown document. `/testmodel <id>` for a quick single-model smoke test.
- **CLI:** `tiiny-bridge cli modeltest --suite=coding --models=all --out=report.md` — unattended, scriptable, cron-able (V2 scheduled jobs: "benchmark every new model weekly").
- **MCP tool** `model_test` (async) so an agent can ask "which installed model is fastest for coding?" and get data.

### M6 — Safety and invariants
- Strictly sequential; always unload between models; RAM-fit preflight before each load; one run at a time (P12 queue).
- Per-model and per-prompt timeouts so one hanging model can't stall the whole run; record the timeout and move on.
- Never buffer model weights in router RAM; results store is bounded; big outputs truncated with a note.
- SSE progress handler without `Client.Timeout`.
- `httptest` fake upstream returning canned SSE/usage for runner unit tests (no hardware needed); one manual live-matrix entry in `tiiny-discovery.md`.
- LLM-judge is opt-in and labelled subjective; deterministic checks are the default.

### Suggested order
M1 (sequential runner + perf metrics + SSE) → M4 (leaderboard + Markdown export) → M3 (suites, incl. Hungarian) → M5 WebUI → M5 CLI/Telegram → M2 quality checks → M4 regression mode → M5 MCP. Shares the queue (P12), catalog (P7), eval format (R3), and benchmark store with the rest of the plan.

---

## Part E — Making the Telegram parts fully complete

Current state (verified): ~50 commands (`/ask /models /load /unload /hf_* /img /tts /embed /web /vault /vpn /wg_peer /wifi_* /power /tiiny_* /client_config /set /settings …`), photo→OCR, voice→ASR, polling **and** webhook (secret-verified), user-ID whitelist, async delivery (`X-Tiiny-Telegram-Chat-ID`). It is powerful but still a flat command list. This is the punch-list to make it a **complete, self-sufficient interface** — anything you can do in the WebUI, doable from a phone. Extends `EXTENSION-PROPOSAL.md` Round 3 (T0–T9, S1–S5); don't duplicate those IDs.

### E-TG-1 — Interactivity (the biggest gap: it's still type-only)
- **Inline keyboards + `callback_query`** (Round 3 T1): `/menu` as a home screen (Status · Models · Media · Network · Power). `/models` → each model a [Load] button; `/running` → [Unload]; destructive actions → [Confirm]/[Cancel]. Command table maps `callback_data` (≤64 B, use short IDs + index map) → handler.
- **Streaming answers** (T2): `sendChatAction: typing`, then one message updated via `editMessageText` ≤ once/1.5 s, footer with model + tokens/s.
- **Force-reply flows:** multi-step actions (e.g. `/wg_peer` name → allowed-IPs) via `force_reply` instead of long one-line syntax.

### E-TG-2 — Conversational, not just `/ask` (T3)
- Plain (non-command) messages continue a **per-chat conversation** with bounded history (LRU, byte-capped — router RAM); `/new` resets, `/system <text>` sets a per-chat system prompt, `/model <id>` a per-chat default (incl. `hf.co/`), `/temp`, `/max_tokens` per chat.
- `/regenerate` and `/continue` on the last answer. `/stop` cancels an in-flight generation (ties to `/interrupt`).
- Reply-to-a-message to quote it as context.

### E-TG-3 — Complete the media surface (T5)
- Documents: PDF/image → OCR; `.txt/.md` → chat context; caption `/vault` → streamed Vault upload; **GGUF document → `hf-upload`** (H-WIDE-5) so you can install a model from your phone.
- Outputs: `/img` → `sendPhoto` (gallery via media groups); `/tts` → `sendVoice` (OGG/Opus); ASR/`/transcribe` → `.srt`/`.vtt` document; long text answers → `.md` document when over the limit.
- Photo + caption → vision model if loaded, else OCR-then-answer.
- Album/media-group handling (multiple photos in one batch).

### E-TG-4 — Formatting and UX polish (T4, T6)
- `parse_mode: MarkdownV2`/HTML with correct escaping; code blocks rendered; auto-fallback to plain text on Telegram parse errors.
- `setMyCommands` at startup from the command table so the "/" menu matches the code exactly; per-scope command lists (admin vs user). Categorised `/help models|media|network|power`.
- UTF-16-aware splitting (Round 6 B8) so Hungarian/emoji never break.
- Localised bot replies (HU/EN) from one dictionary, per-chat `/lang`.

### E-TG-5 — Roles, security, limits (T8, ties to N-series)
- Role tiers from the whitelist: `admin` (power/flash/VPN/Wi-Fi/tokens), `user` (ask/media/status), `guest` (one small model, read-only status). `--telegram-admins` / `--telegram-users` / `--telegram-guests`.
- **Confirmation** for destructive commands (Round 6 B6/T0c): inline [Confirm]/[Cancel] with a short-lived code; applies to `/tiiny_shutdown /tiiny_reboot /restart /unload_all /power off /hf_del /factory*`.
- **Secret hygiene** (B6): `/client_config` and `/wg_peer` redact tokens/keys in chat or send as a self-destructing document with a warning; admin-only.
- Per-user rate limit (P9 token bucket); lockout alerts (N4). `/whoami` shows your role + limits.

### E-TG-6 — Proactive push (T7, P11) — the official app has none
- Subscriptions per chat: `/alerts on|off`, choose events (device up/down, failover USB↔Wi-Fi, watchdog restart, NPU temp/RAM threshold, HF import/model-test done or failed, quota hit, auth lockout). Quiet hours.
- `/digest daily HH:MM` — scheduled usage/health summary (V2 jobs).
- Reuse `telegram_async.go` for all long operations (pulls, imports, research, model-test) so nothing is cut by request timeouts.
- Rate-limit alerts; never storm on a flapping link.

### E-TG-7 — Full feature parity surfaces
- **Research** (R-series): `/research <q>` → progress edits → report + `.md`.
- **Model testing** (Part D): `/benchmark [suite] [models]`, `/testmodel <id>` → leaderboard + `.md`.
- **Logs/diagnostics** (Part C): `/logs [level] [filter]`, `/errors`, `/report` (L7 bundle as a document), `/about` (repo link + version), `/donate` (Part B D1).
- **Presets** (V3): `/preset list|use <name>` to switch system-prompt+model+params.

### E-TG-8 — Reliability and operability
- Polling: single-flight (no overlapping `getUpdates`), exponential backoff on `getUpdates`/`sendMessage` failures, honour Telegram `429 retry_after`, resilient offset persistence so a restart doesn't replay or skip.
- Webhook: validate `setWebhook` on boot, auto-recover if Telegram drops it, health-check the secret; `--telegram-mode auto` picks webhook when a public HTTPS URL (N7) exists else polling.
- Graceful degradation: when the device/tunnel is down, reply "Tiiny offline" and (optionally) queue the prompt for when it returns.
- Idempotency: dedupe repeated `update_id`s; ignore edits/old updates after restart.

### E-TG-9 — Structure and tests (T9)
- Split `telegram.go` (951 lines) into `telegram_api.go` (send/edit/split/keyboards), `telegram_commands.go` (one `map[string]command{category, role, usage, handler}`), `telegram_media.go`, `telegram_conv.go` (E-TG-2 state). Kills the `switch`+`HasPrefix` chain (AGENTS.md §3.3/§3.4).
- `httptest` fake Telegram API + fake Tiiny upstream; table tests for command routing, role gating, UTF-16 split, callback dispatch, confirm flow. No live bot needed for CI.

### E-TG-10 — Serverless (tgcloud) completion (S-series)
- Thin forwarder to a bridge `POST /router/telegram/command` so every Go command above also works serverless (S1).
- Mini App UI: Dashboard/Chat/Models, validating Telegram `initData` HMAC (S2); history/settings/usage in the tgcloud DB (S3); timeout+retry+offline queue around `callBridge`, async for long answers (S4); tests + a README deploy checklist (S5); secrets out of committed source (Round 6 B-equivalent / T0d).

### Suggested order
E-TG-9 (refactor + tests first) → E-TG-4 (commands/menu/format) → E-TG-1 (keyboards/streaming) → E-TG-5 (roles/confirm/secrets) → E-TG-2 (conversation) → E-TG-3 (media) → E-TG-8 (reliability) → E-TG-6 (alerts) → E-TG-7 (research/benchmark/logs parity) → E-TG-10 (serverless). Everything shares the command table, async delivery, queue (P12), and token bucket (P9) with the rest of the plan.

---

## Part F — Getting more out of the Tiiny Pocket hardware itself

Known resources (verified in `tiiny-discovery.md` / `tiiny-interfaces.md`): **48 GB NPU** (native toolkits: Qwen3.6-35B-A3B MoE, Qwen3.5-9B, Qwen3-4B, plus image models Z-Image-Turbo / FLUX.2-klein-4B / ERNIE-Image-Turbo), **32.1 GiB host RAM + aarch64 CPU** (Ollama/GGUF in the OpenWebUI container), **~313 GiB free storage**, multimodal endpoints (image, TTS, ASR, OCR, video, embeddings), **Vault KB** (`kb.tiiny.local`), **Connectors/custom MCP** (`connector.api.tiiny`), **Agent store** (`agents.*`, `p8800.*`), webapp containers, and `ac_power` control. Most of this sits idle most of the time. Ideas to use it fully:

### F1 — Use both compute pools at once (NPU + CPU)
The NPU and the host CPU/RAM are independent. Today one model runs at a time. Run a **big model on the NPU** (e.g. 35B-A3B) **and** a small GGUF on the CPU (e.g. 1–4B in Ollama) simultaneously:
- **Router model:** a tiny CPU model classifies each request (chat / code / quick answer / tool call) and routes it — trivial questions never wake the big model.
- **Speculative helpers:** the CPU model drafts titles, summaries, embeddings, tags, commit messages while the NPU does the main answer.
- **Fallback:** when the NPU is busy or loading, the CPU model answers short requests instead of returning `529` (extends P8).
Expose as a `--compute-plan` with a resource table and RAM guard.

### F2 — Pipelines across modalities (things no single endpoint does)
Chain the device's own models via a small pipeline runner (`/router/pipelines`, JSON-defined steps, sequential, bounded):
- **Voice assistant:** voice note → ASR → LLM → TTS → voice reply (Telegram end-to-end, fully offline).
- **Meeting/lecture:** audio file → ASR with timestamps → summary + action items + `.srt`.
- **Document intake:** photo/PDF → OCR → structured JSON (invoice, receipt, form) → Vault.
- **Illustrated answer:** LLM answer → prompt extraction → image model → message with image.
- **Video storyboard:** text → scene prompts → image per scene → (video model once it works, see P4).
Pipelines are data, not code; each step is an existing endpoint.

### F3 — Vault KB as a real private RAG
- Map and document the full `/manage/vault/kb/*` API (open gap, discovery item 8).
- **Auto-ingest:** watch folders on the PC (CLI `sync`), Telegram documents, web pages (`web_fetch`), research reports (R-series) → Vault, with dedupe.
- **RAG everywhere:** an `X-Tiiny-RAG: vault` header or `rag: true` param on `/v1/chat/completions` retrieves Vault context first, for **any** client (Codex, OpenWebUI, Telegram) — not only the official app.
- Citations back to Vault documents; per-token Vault scopes (N2).

### F4 — Use the Connectors and Agent store
- Inventory `connector.api.tiiny` (custom MCP) and `agents.*` endpoints; expose them through the bridge's MCP server so external agents can use Tiiny's own connectors.
- Register the **bridge's own MCP tools** (web search, research, model-test, router control) as a Tiiny connector, so the on-device agents gain them too — two-way integration.
- Mirror the agent store list in the WebUI with install/start/stop.

### F5 — Background batch work while idle
Storage is large and the device is idle most of the day. A **night queue** (V2 scheduled jobs):
- bulk embedding of documents, photo library captioning/OCR, transcription of a podcast/audio folder, translation of documents, model-test regression runs (Part D), pre-pulling models.
- Runs only when no interactive request is active; preempted instantly by user traffic (priority queue in P12).
- Results land in Vault or a download folder; Telegram digest in the morning.

### F6 — Storage as a model and media library
- ~313 GiB free: keep many GGUF quants and a **hot/cold model cache** (most-used stay ready, others kept on disk), with one-click switch (H-WIDE-7).
- A small **file share** for generated images/audio/transcripts (`/router/files`, streamed, scoped tokens) so results are reachable from any device.
- Storage dashboard: per-model size, last used, and "safe to delete" suggestions.

### F7 — Warm start and power management
- Track model load times; **pre-load** the likely-next model based on time of day/usage (the watchdog already pins one model).
- `ac_power` + note that Tiiny does not auto-power-on after power loss: document a smart-plug/UPS recipe and detect "device returned after outage" to re-pin the model and send a Telegram notice.
- Idle policy: unload big models after N minutes of inactivity to keep the device cool and responsive; expose NPU temperature/RAM trends (L4 metrics).

### F8 — Image and media generation as first-class features
- Image models (Z-Image-Turbo, FLUX.2-klein-4B, ERNIE-Image-Turbo) via one `/v1/images/generations` facade with presets (size, steps, seed), a gallery in the WebUI, and `/img` variations in Telegram.
- Image-to-text via OCR/vision for alt-text generation; batch image jobs in the night queue (F5).
- Fix and finish video (P4) and TTS/ASR quirks, then expose them through pipelines (F2).

### F9 — Multi-device and local network services
- Multiple Tiiny devices (discovery already lists devices): **load-balance** by model availability, or dedicate one device per role (chat vs image).
- Serve as the **home network AI** for other services: OpenAI-compatible endpoint for Home Assistant, Paperless-ngx (OCR/classification), Immich (image search via embeddings), Nextcloud Assistant, Obsidian/Logseq plugins — each with its own scoped token (N2). Provide ready config snippets via `/router/client-config` (E5).

### F10 — Measure what the device really can do
Use Part D (model testing) to publish a living **capability sheet**: tokens/s per model and quant on NPU vs CPU, max context that stays fast, image generation seconds per size, ASR real-time factor. Keep it in `tiiny-discovery.md` and in the WebUI, so users pick the right model per task instead of guessing.

### Suggested order
F3 (Vault RAG — biggest everyday win) → F1 (NPU + CPU together) → F2 (pipelines, starting with the voice assistant) → F5 (night queue) → F7 (warm start / power) → F8 (media) → F9 (home services) → F4 (connectors/agents, after endpoint discovery) → F6 → F10 (continuous).
Invariants as everywhere: heavy work on the Tiiny host, never the router; bounded memory; streamed bodies; scoped tokens; normalized errors.

---

## Part G — Pre-LAN readiness: what the bridge still needs to run unattended

Verified on the current tree (2026-12-09): `tiiny-bridge.openwrt` defaults to `LISTEN_ADDR="0.0.0.0:11435"` with `BRIDGE_AUTH_TOKEN=""`; there is no auto-generated token, no CIDR allowlist, no CSP, no `MaxBytesReader`, no `IdleTimeout`, and no config export/import yet. Split into **blockers** (do before plugging into the LAN) and **autonomy** items (needed to run for weeks without you).

### G-BLOCK — must be done before connecting to the LAN
1. **Never start open.** Until N1 lands, the init script must refuse to start (or bind to `127.0.0.1` only) when `LISTEN_ADDR` is not loopback and `BRIDGE_AUTH_TOKEN` is empty. Today anyone on the LAN can reach `/router/factory-reset`, firmware flash, VPN, Wi-Fi and power, with the Tiiny token injected for them.
2. **Remove the `/tmp` binary override.** The init script runs `/tmp/tiiny-bridge` if it exists (`[ -x /tmp/tiiny-bridge ] && PROG=/tmp/tiiny-bridge`). `/tmp` is world-writable RAM: any process that can write there gets its binary run as root at next restart, and the override disappears after reboot, so the router silently runs a different version. Use only `/usr/bin/tiiny-bridge`; for testing use an explicit `TIINY_BRIDGE_BIN` set by root.
3. **Secrets out of the init script.** Tokens/passwords (`TIINY_PASSWORD`, `BRIDGE_AUTH_TOKEN`, `TELEGRAM_BOT_TOKEN`, `DYNDNS_TOKEN`) live as plain variables in `/etc/init.d/tiiny-bridge`, which is overwritten on package update and included in backups. Move them to UCI (`/etc/config/tiiny-bridge`, `0600`) or `/etc/tiiny-bridge/secrets.env` (`0600`, root), and read them in `start_service`.
4. **Scoped tokens and admin from LAN only** (N2, N5 minimal): at least separate an admin token from client tokens, and refuse admin routes from non-RFC1918 source IPs.
5. **Constant-time token compare, JSON body cap, server timeouts** (N3/N6 minimal): `ConstantTimeCompare`, `MaxBytesReader` on JSON routes (not uploads), `IdleTimeout`, `MaxHeaderBytes`.
6. **TiinyOS relay off by default and bound to LAN** (`TIINYOS_COMPAT="false"` stays default; when on, bind to the LAN IP, never `0.0.0.0` on a WAN-facing router). Confirm with `netstat -lnp` that only the intended ports listen.
7. **Firewall check on the router:** WAN zone must not accept `11435`, `80`, `5555`, `39217/39218`; only the WireGuard port if used. Add this check to `scripts/` as a read-only `preflight.sh`.
8. **Remove the Python scripts** the coding LLM created (`scripts/hf-safetensors-to-gguf.sh`, `scripts/gguf-merge-import.sh` use `python3`) — AGENTS.md invariant 11.

### G-AUTO — needed for weeks of unattended operation
1. **Never give up restarting.** `procd_set_param respawn 3600 5 5` stops respawning after 5 crashes in an hour, leaving the bridge dead until reboot. Use `respawn 3600 5 0` (unlimited retries) plus a crash counter in the log/Telegram alert; enable the router's hardware watchdog (`procd` + `/dev/watchdog`) for full hangs.
2. **Clock before TLS/auth.** The router boots at `2023-04-27`. On start: if the clock is before the build date, run NTP (`ntpd -q -p pool.ntp.org` when online) or set from the Tiiny `Date` header / a LAN peer; block DynDNS/TLS/ACME/webhook until the clock is sane; log and expose it in `/health`. Currently only manual `POST /router/time` exists.
3. **Boot ordering and dependencies.** Wait for the USB gadget interface / Wi-Fi link to the Tiiny before declaring ready (don't crash-loop when the Tiiny is still booting); start Telegram polling only after network + clock are up. `START=95` is fine, but add a readiness loop with backoff.
4. **Recover from Tiiny power loss.** Tiiny does not auto-power-on after AC loss. Detect "device unreachable for N minutes" → Telegram alert with the exact action needed; after it returns, re-login (`--tiiny-password`), re-pin the model, re-start `wa-openwebui`, and announce "recovered".
5. **Token refresh.** The captured Tiiny token can expire; refresh it automatically (auto-login on `401` once, with backoff), never crash-loop on bad credentials.
6. **Memory safety under load.** Keep `GOMEMLIMIT=14MiB`/`GOGC=50`, add a soak test: 24 h of mixed traffic (SSE chat, pulls, Telegram) watching RSS; cap every map/ring (logs, sessions, conversation memory, model-test results). OOM-kill means a reboot loop on a 24.9 MB router.
7. **Persistent settings without flash wear.** Runtime changes made in the WebUI/Telegram (`/set`, pinned model, tokens) must survive reboot: write them atomically to UCI/`/etc/tiiny-bridge/state.json` only on change (debounced), never on every request.
8. **Config backup before any risky action** (P15 minimal): export JSON (secrets redacted unless asked) and offer it before flash/factory reset; keep the last export on the PC via CLI.
9. **Safe update path.** `tiiny-bridge` self-update from a signed/hashed release (SHA-256 check, keep previous binary, automatic rollback if the new one fails health checks within N minutes). Sysupgrade instructions must keep `/etc/config/tiiny-bridge` (`/etc/sysupgrade.conf`).
10. **Health and self-test endpoint.** `/health` should report: device reachable (USB/Wi-Fi), Tiiny auth valid, clock sane, OpenWebUI up, pinned model loaded, Telegram connected, free RAM, last error. The Telegram `/selftest` and a cron-able `cli doctor` use the same check.
11. **Log retention off-box** (Part C L3): the 150-line RAM ring is lost on every crash/reboot — exactly when you need it. Forward to the PC/Tiiny host or keep a small crash log written once on panic.
12. **Alerting** (T7/P11 minimal): crash/restart, device down/up, auth failure, disk/RAM pressure, update rollback → Telegram, rate-limited.

### G-TEST — verify before leaving it alone
- Fresh-flash dry run on the WR1043ND following the docs exactly (no tribal knowledge), with `preflight.sh` passing.
- Pull the USB cable / Wi-Fi / Tiiny power while a chat streams: the bridge must fail over or report, never hang or die.
- Reboot the router with no internet: it must come up, serve LAN clients, and recover clock/Telegram when WAN returns.
- 24 h soak (G-AUTO 6), then a reboot, then check settings persisted (G-AUTO 7).
- From a second LAN device without a token: every route must answer `401`, except `/health` (minimal) and the static WebUI shell.

### Suggested order
G-BLOCK 1 → 2 → 3 → 7 → 8 → 4–6, then G-AUTO 1 → 2 → 3 → 10 → 5 → 4 → 7 → 6 → 11 → 12 → 8 → 9, then G-TEST. G-BLOCK items are small and should jump ahead of every feature in both proposal files.

---

## Part H — Scenario catalogue: broader use and deeper use in programming

Each scenario names the user, the flow, and **what the bridge still needs** (gap → proposal ID or new item). Scenarios marked ★ are the highest value per effort. All of them assume the Part G blockers are done.

### H1 — Programming and software development

1. ★ **Local coding agent backend (Codex CLI, OpenCode, Claude Code, Aider, Continue, Cline, Zed, Cursor custom model).**
   - Flow: the client points at `/v1`, `/anthropic` or `/ollama`; the bridge serves the NPU model.
   - Gaps: per-client config generator for every tool (E5), tool-calling and `json_schema` compatibility tests (P16), long-stream keep-alive (N12), and an `X-Tiiny-Served-By` header for debugging.
2. ★ **Two-tier coding: small fast model plus big model.**
   - Flow: autocomplete/FIM (fill-in-the-middle) on a small CPU GGUF; chat and refactoring on the NPU model.
   - Gaps: a `/v1/completions` FIM endpoint (`prompt` + `suffix`) mapped to Ollama/llama.cpp, per-route model defaults (`--fim-model`), and F1 (NPU + CPU together).
3. **Commit, PR and changelog writer.**
   - Flow: a `git` hook or `tiiny-bridge cli commit-msg` reads the staged diff and gets a message back.
   - Gaps: a CLI subcommand that sends the diff with a size cap; prompt presets (V3); zero network egress.
4. **Offline code review in CI (self-hosted runner on the LAN).**
   - Flow: the runner calls the bridge with the PR diff and posts the comments.
   - Gaps: the batch API (V2), a scoped CI token (N2), a deterministic temperature preset, and a JSON output schema for findings.
5. **Private codebase Q&A (RAG over repos).**
   - Flow: index a repo into Vault, then ask questions with file:line citations.
   - Gaps: a code-aware chunker (by function, Go/JS/shell first), F3 Vault RAG, an MCP tool `code_search`, and incremental re-index on `git pull`.
6. ★ **MCP tool provider for agents.**
   - Flow: Claude Code/Cursor use the bridge MCP for `web_search`, `research`, `model_test`, `vault_search`, `transcribe`, `generate_image`, and router/device tools.
   - Gaps: P14 tool table, async tools with start/poll, and per-tool scopes.
7. **Delegated sub-agent work.**
   - Flow: a cloud agent hands cheap or private sub-tasks to the local model through MCP: summarise logs, classify, extract, translate.
   - Gaps: an MCP tool `local_llm` with token budget and model choice, plus cost/latency reporting.
8. **Test generation and fuzz inputs.**
   - Flow: generate table-driven test cases or fuzz seeds for a function locally.
   - Gaps: a preset plus JSON-schema output; for Go, a CLI that writes `_test.go` drafts into a scratch dir, never straight into the repo.
9. **Log and stack-trace explainer.**
   - Flow: pipe a failing build or test log into `tiiny-bridge cli explain`.
   - Gaps: a CLI stdin mode with a size cap, and secret redaction before sending (tokens and keys in logs).
10. **Shell assistant.**
    - Flow: `tiiny-bridge cli sh "find large files changed this week"` → proposed command. Nothing runs without confirmation.
    - Gaps: a preset with an OS/shell hint, and a dry-run-only output format.
11. **Documentation assistant.**
    - Flow: README/API docs drafts and translations (English-only docs rule respected).
    - Gaps: a Markdown output preset, and diff-style suggestions.
12. **Structured extraction for apps.**
    - Flow: your own app sends text, gets JSON (invoices, tickets, forms) via `response_format: json_schema`.
    - Gaps: schema enforcement with a validate-and-retry loop in the bridge (repair invalid JSON once), plus P16 tests.
13. **Embeddings for app developers.**
    - Flow: semantic search, dedupe, clustering in your own projects.
    - Gaps: a stable `/v1/embeddings` across NPU/Ollama, `/v1/rerank` (P13), batching limits, and dimension metadata in `/v1/models`.
14. **Prompt and model regression testing for LLM apps.**
    - Flow: keep a prompt suite and re-run it on every model or prompt change.
    - Gaps: Part D runner plus regression diff, CI-friendly exit codes from `cli modeltest`.
15. **SDK quick-starts.**
    - Flow: one-page examples for Go, JS/TS, curl, OpenAI SDKs, LangChain/LlamaIndex (JS), Vercel AI SDK, and n8n.
    - Gaps: `go-bridge/sdk-examples.md` plus `/router/client-config?client=…` for each, with no Python examples (invariant 11).
16. **Local OpenAI-compatible test double.**
    - Flow: developers point integration tests at the bridge instead of a paid API.
    - Gaps: a deterministic "mock" model (echo, fixed reply, scripted SSE) behind a flag for CI.
17. **Pair programming over Telegram.**
    - Flow: send a code snippet or file, get a review, fix or explanation, with code blocks rendered.
    - Gaps: E-TG-3 documents as context, E-TG-4 formatting, and a per-chat coding preset.
18. **Codebase migration helper.**
    - Flow: bulk "rewrite these 200 files from pattern A to B" as night jobs, producing patches for human review.
    - Gaps: the batch API plus F5 night queue, patch output (unified diff) only, never auto-apply.

### H2 — Everyday, home and personal use

19. ★ **Private voice assistant.**
    - Flow: Telegram voice note → ASR → LLM (+ Vault) → TTS voice reply, fully offline.
    - Gaps: F2 pipeline and E-TG-3 `sendVoice`.
20. **Smart home brain (Home Assistant).**
    - Flow: Home Assistant's OpenAI-compatible conversation agent points at the bridge for local intent handling.
    - Gaps: a client-config profile, tool calling compatibility, and low-latency small-model routing (F1).
21. **Document inbox (Paperless-ngx style).**
    - Flow: scanned letters → OCR → classify, tag, summarise → Vault, with Telegram notification of anything due.
    - Gaps: F2 document pipeline and the structured extraction preset (#12).
22. **Photo library search.**
    - Flow: night-queue captions and embeddings for photos, then search "beach with dog" from Telegram or WebUI.
    - Gaps: F5 queue, an image-caption model path, vector search in Vault or a small local index.
23. **Meeting, lecture and podcast notes.**
    - Flow: audio → transcript with timestamps → summary, action items, `.srt`.
    - Gaps: F2 pipeline, long-audio chunking with streamed upload.
24. **Family/household shared AI.**
    - Flow: each member has a token or Telegram account, a quota, and allowed models; kids get a guest profile.
    - Gaps: N2 scopes, P9 quotas, E-TG-5 roles, per-token model allowlist (V1).
25. **Language learning and translation.**
    - Flow: conversation practice with correction (Hungarian ↔ English), voice in and out.
    - Gaps: a preset, the voice pipeline (#19), per-chat language (E-TG-4).
26. **Reading and research companion.**
    - Flow: send a URL or PDF, get a summary plus Q&A, then a deep-research report with sources.
    - Gaps: R-series research, `web_fetch` with a PDF text path, Vault save.
27. **Personal knowledge base.**
    - Flow: Obsidian/Logseq notes synced into Vault, then ask questions across notes.
    - Gaps: a CLI `sync` folder watcher (F3), plugin config snippets.
28. **Creative studio.**
    - Flow: image generation with presets and seeds, illustrated stories, storyboards.
    - Gaps: F8 gallery, F2 illustrated-answer pipeline.

### H3 — Small business, office and education

29. ★ **Offline office assistant for a small team** (law office, clinic, accountant: data must not leave the building).
    - Flow: shared WebUI/Telegram, per-person tokens, Vault with office documents.
    - Gaps: N1–N9 security, the L5 audit log, retention settings, a no-egress mode (`--offline` + web tools off) with a WebUI badge.
30. **Customer-message triage.**
    - Flow: an email/helpdesk tool posts messages, the bridge returns category, urgency and draft reply (JSON).
    - Gaps: structured extraction (#12), a webhook-in endpoint, batch API.
31. **Classroom or lab server.**
    - Flow: students use one Tiiny via the LAN with quotas; the teacher sees usage.
    - Gaps: N2/P9 per-student tokens, bulk token creation (CSV), usage report per token, the queue with fair scheduling (P12).
32. **Kiosk / reception assistant.**
    - Flow: a tablet in the WebUI kiosk mode answers questions from a fixed Vault set.
    - Gaps: a read-only kiosk token and UI mode (single chat, no admin), preset with a fixed system prompt.
33. **Field/offline deployments** (boat, cabin, events, disaster kits).
    - Flow: router + Tiiny on battery, no internet, local Wi-Fi for phones.
    - Gaps: G-AUTO clock handling, offline docs in the WebUI, power-loss recovery (F7), a "no-internet" status banner.

### H4 — Integration and automation

34. **n8n / Node-RED / Zapier-like local automations.**
    - Flow: workflow nodes call `/v1/chat/completions` and receive webhooks from the bridge.
    - Gaps: V2 webhooks, example flows in docs, scoped tokens.
35. **Email assistant via IMAP gateway** (on the PC, not the router).
    - Flow: a small Go companion polls IMAP, summarises/classifies, drafts replies for review.
    - Gaps: a separate Go tool `tiiny-mailer` (stdlib `net/smtp` + minimal IMAP), never sends without confirmation.
36. **Chat platforms beyond Telegram.**
    - Flow: Matrix, Discord, Slack, Signal (via signal-cli REST) bots reusing the Telegram command table.
    - Gaps: refactor the command layer into a transport-neutral `bot_core` (E-TG-9) with thin adapters.
37. **Browser extension / bookmarklet.**
    - Flow: summarise or translate the current page using the bridge.
    - Gaps: CORS allowlist (N6) for the extension origin, a scoped token, a small JS example.
38. **Mobile shortcuts** (iOS Shortcuts, Android Tasker/HTTP Shortcuts).
    - Flow: one-tap "ask Tiiny", "transcribe this", "describe this photo".
    - Gaps: simple JSON endpoints with sync responses, docs with screenshots-free step lists, VPN-only exposure (N5).
39. **Desktop integration.**
    - Flow: a tray app or global hotkey sending the clipboard to the bridge (Linux first, since the official app is Windows/macOS only).
    - Gaps: a Go CLI `clip` subcommand, desktop notification via `notify-send`.
40. **Multi-Tiiny / multi-site.**
    - Flow: home and office devices behind one bridge or federated bridges over WireGuard.
    - Gaps: F9 load-balancing, device labels in the catalog, per-device health.

### H5 — Cross-cutting items these scenarios reveal (new, not yet in other proposals)

- **X-FIM:** `/v1/completions` with `suffix` (fill-in-the-middle) for editor autocomplete (#2).
- **X-JSON:** server-side JSON-schema validation with one automatic repair retry (#12, #30).
- **X-MOCK:** deterministic mock model for CI and app tests (#16).
- **X-REDACT:** secret redaction before prompts leave the client (CLI stdin, logs) (#9).
- **X-KIOSK:** read-only kiosk UI mode and token type (#32).
- **X-BOTCORE:** transport-neutral bot command core with Telegram/Matrix/Discord adapters (#36).
- **X-EGRESS:** a single "no data leaves the LAN" switch that disables web tools, DynDNS, external search and Telegram cloud, shown as a badge (#29, #33).
- **X-SCENARIOS doc:** `go-bridge/scenarios.md` turning each ★ scenario into a 5-minute recipe (client config, preset, token scope, test command). Link it from README.

### Suggested order
After Part G and the security baseline: #1 + #6 (coding agents, MCP) → X-JSON + #12 → #2 X-FIM → #19 voice assistant → #5 code RAG (with F3) → #29 office mode (X-EGRESS + audit) → X-SCENARIOS doc → the rest as demand shows.

---

## Part I — Selectable WebUI theme: "Pastel Night" (black base, baby blue → pastel pink gradient)

Owner request (2026-12-09): add a **selectable** theme to the WebUI — black background, a simple design, with a baby-blue to pastel-pink gradient as the accent. The current default theme stays available.

### Current state (verified)
`go-bridge/webui.html` line 8 defines every colour in one `:root` block: `--bg #0f172a`, `--card #1e293b`, `--muted #94a3b8`, `--text #f1f5f9`, `--accent #38bdf8`, `--ok`, `--warn`, `--err`, `--border #334155`. There is no theme switch and no `prefers-color-scheme` handling. Because all colours already go through variables, a theme is mostly a second variable set.

### Required first step (AGENTS.md §3.1)
Run `modern-web-guidance` before touching CSS. Suggested searches, one per capability: `"theme switcher"`, `"dark mode toggle"`, `"css custom properties theming"`, `"gradient text"`, `"color contrast"`, `"reduced motion"`. Retrieve the matching guides plus `css` and `accessibility`, and list the applied IDs in the report. Record the theme in `go-bridge/webui-guidance.md`.

### Design tokens
Apply via `<html data-theme="pastel-night">`; keep the current values as `data-theme="classic"` (default).

| Token | Value | Use |
|---|---|---|
| `--bg` | `#000000` | page background (pure black) |
| `--card` | `#0d0d10` | cards/panels, barely lifted from black |
| `--border` | `#24242b` | card and input borders |
| `--text` | `#f5f5f7` | body text |
| `--muted` | `#a1a1aa` | secondary text |
| `--baby-blue` | `#89cff0` | gradient start |
| `--pastel-pink` | `#f8c8dc` | gradient end |
| `--accent` | `#b9c8ee` | single-colour accent (midpoint), links, focus ring |
| `--accent-gradient` | `linear-gradient(135deg, var(--baby-blue), var(--pastel-pink))` | header bar, primary buttons, active tab, progress bars |
| `--on-accent` | `#0a0a0c` | text on gradient/accent surfaces (dark text, not white) |
| `--ok` / `--warn` / `--err` | `#86efac` / `#fcd34d` / `#fca5a5` | pastel status colours, still readable on black |

### Design rules ("simple")
- Flat black surfaces, no shadows, no glassmorphism, no background images. The gradient is the **only** decoration, used sparingly: the top header line or bar, primary buttons, the active tab or section marker, progress bars, and optionally the page title as gradient text.
- Secondary buttons: black with a 1px `--border` outline and `--text`. On hover, the outline switches to the gradient (via `border-image` or a pseudo-element).
- Inputs: `--card` background, `--border` outline, focus ring in `--accent` (2px, visible on black).
- Rounded corners stay as they are now; one radius value across the UI.
- Text on the gradient is always `--on-accent` (dark). Never put white text on the pastel gradient.

### Accessibility requirements
- Contrast: body text and muted text on black, and `--on-accent` on both gradient endpoints, must meet WCAG AA (4.5:1 for text). Check every token pair with a contrast tool and record the ratios in `webui-guidance.md`.
- Status must never be conveyed by colour alone: keep the text labels and icons beside the ok/warn/err colours.
- Respect `prefers-reduced-motion`: no animated gradients. If a subtle animation is ever added, disable it under reduced motion.
- The theme switch needs a real `<select>` or button group with a visible label, reachable by keyboard.

### Behaviour
- A theme selector in the header: `Classic` / `Pastel Night` (structure allows more themes later as extra `[data-theme]` blocks, table-driven).
- Saved in `localStorage` (`tiiny-theme`) and applied **before first paint** by a tiny inline script in `<head>` to avoid a flash of the wrong theme.
- With no saved choice, use `Classic` (the owner can later decide whether Pastel Night becomes the default).
- Also expose `GET/POST /router/settings` field `ui_theme` so the choice can follow the router across browsers. This is optional and comes after the client-side switch.
- The Telegram Mini App (S2) should reuse the same tokens if it is built.

### Constraints (unchanged)
Single embedded file, no CDN, no external fonts, no npm build step, works over plain HTTP. Keep the added CSS small (target under ~2 KB) because the WebUI is embedded in the MIPS binary.

### Definition of Done
- Both themes render every existing section without unreadable text. Check at a 375 px mobile width and on desktop.
- The theme persists across reloads with no flash.
- The modern-web-guidance IDs and contrast ratios are listed in the report and in `webui-guidance.md`.
- A `CHANGELOG.md` `[Unreleased]` "Added" entry.

### Placement in the plan
Small and independent. Do it right after B1 (the first WebUI change, which sets up `webui-guidance.md`), and before the larger W1 navigation rework, so W1–W8 are built on theme variables from the start.

---

## Part J — Cybersecurity use with Kali Linux and BlackArch (authorized work only)

**Why Tiiny fits security work:** engagement data (client hostnames, credentials found, vulnerabilities, internal network maps) must not be sent to a cloud LLM. A local model on the LAN or over WireGuard keeps everything in-house, works on air-gapped test networks, and has no per-token cost for large tool outputs.

**Ground rules for every item in this part:**
- **Scope first:** use only against systems you own or are authorized in writing to test (pentest contract, bug bounty scope, CTF, your own lab).
- **Human in the loop:** the model analyses, explains, plans and drafts. It never launches scans or exploits on its own. Any command it proposes is shown for review and run by the human.
- **No Python in this repo** (AGENTS.md invariant 11). Kali/BlackArch tools themselves may be Python; the bridge only consumes their **outputs**, and all integration code is Go or POSIX shell.

### J1 — Kali / BlackArch client setup ★
- `/router/client-config?client=kali` profile: `~/.config` snippets for OpenAI-compatible terminal clients, shell env (`OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL`), and the `tiiny-bridge cli` binary for `linux/amd64` and `linux/arm64` (Kali on Raspberry Pi / NetHunter).
- Connect over WireGuard (N9) from the testing laptop; a dedicated scoped token `security` (N2) with **no admin scope**.
- Packaging: a `PKGBUILD` for BlackArch/Arch users and a `.deb` for Kali, both just the static Go binary + man page. No network calls at install time.

### J2 — Tool-output analysis (the biggest daily win) ★
`tiiny-bridge cli sec <tool> <file|->` parses output and sends a structured summary to the model with a security-analyst preset. Parsers in Go, table-driven per tool:
- **nmap XML** (`-oX`): hosts, open ports, services, versions → prioritised findings, likely misconfigurations, suggested *manual* verification steps.
- **masscan / rustscan** lists, **nikto**, **whatweb**, **wpscan JSON**, **nuclei JSONL**, **ffuf/gobuster** results, **testssl.sh** output, **sslscan**, **enum4linux-ng JSON**, **crackmapexec/netexec** logs.
- Generic mode for any text log, with a size cap and chunking.
- Output: Markdown summary + JSON findings (`host`, `port`, `issue`, `severity`, `evidence`, `next_check`), so results can be merged across tools.
- Secret redaction (X-REDACT) for cleartext credentials found during testing before they reach logs; prompt contents never stored by default (L5).

### J3 — Report writing assistant ★
- Turn the merged JSON findings into report sections: executive summary, technical findings, risk rating rationale, remediation, retest notes. Templates for common formats (PTES-style, OWASP WSTG-style).
- Consistent severity wording; the model drafts, the tester edits. Export Markdown → PDF via existing local tooling (pandoc on the PC).
- Hungarian and English output per report (client language).

### J4 — Offline knowledge base for engagements
- Vault (F3) loaded with: offline CVE/NVD snapshots (JSON feeds), CISA KEV list, OWASP cheat sheets, MITRE ATT&CK (STIX JSON), CWE, GTFOBins/LOLBAS (as reference), your own methodology notes and past (sanitised) findings.
- Night-queue job (F5) refreshes these feeds when online; works fully offline afterwards.
- RAG queries like "which of these service versions have known exploited CVEs?" answered with citations to the feed entries, not model memory.

### J5 — Defensive / blue-team scenarios
- **Log triage:** auth.log, journald, nginx/Apache, Windows EVTX exported as JSON, firewall logs → suspicious events, timeline, plain-language explanation.
- **IDS triage:** Suricata `eve.json` and Zeek logs → group alerts, drop noise, explain the top issues.
- **Detection engineering:** draft Sigma rules, YARA rules and Suricata signatures from an incident description or sample artefacts (strings, hashes, behaviour) for human review and testing.
- **Hardening review:** feed `sshd_config`, nginx configs, firewall rules, `lynis` reports, OpenWrt configs → findings and fixes.
- **Phishing analysis:** paste raw email headers/body → SPF/DKIM/DMARC reading, suspicious indicators, IOC extraction (domains, URLs, hashes) defanged in output.
- **Incident notes:** turn a chaotic incident chat log into a timeline and post-incident report.

### J6 — CTF and lab training
- Explainer mode for CTF categories (web, crypto, forensics, reversing, pwn) on **lab and CTF targets**: explain concepts, review the learner's reasoning, give graded hints instead of full answers (preset "hint level 1–3").
- Lab inventory in the WebUI: your own vulnerable VMs (e.g. Metasploitable, DVWA, Juice Shop) as notes with scope tags.
- Model testing (Part D) suite `security-knowledge` to see which local model explains security topics best.

### J7 — MCP tools for security agents (read and analyse only)
Expose through the bridge MCP server, for Claude Code/Cursor-style agents running on the tester's machine:
- `sec_parse` (J2 parsers), `sec_findings_merge`, `cve_lookup` (offline feed, J4), `attack_lookup` (MITRE technique info), `report_section` (J3).
- **No** MCP tool that executes scanners or exploits. Execution stays with the human in their own terminal. Document this boundary in `mcp-setup.md`.

### J8 — Engagement isolation and evidence hygiene
- **Per-engagement workspace:** `--engagement <name>` / WebUI selector. Separate Vault collection, conversation history and findings per client; one-click export and **secure wipe** at the end of the engagement (retention policy).
- Audit log (L5) records which token queried which engagement data.
- X-EGRESS "no data leaves the LAN" switch on by default for engagement workspaces (no web tools, no external search, no Telegram cloud delivery of findings).
- Telegram: findings are never sent to Telegram unless explicitly enabled per engagement (Telegram is a third-party cloud).

### J9 — Securing the Tiiny and the bridge themselves
The discovery doc already records serious device issues: OpenWebUI accepts **well-known bootstrap admin credentials**, and its tool-creation endpoint allows **code execution** inside the container. Before using Tiiny for security work (and on any shared LAN):
- Change the OpenWebUI admin credentials and store the new ones in the bridge secrets (G-BLOCK 3); the `openWebUIToken` login must use them instead of the defaults.
- Restrict `:9891` to the bridge only (firewall rule on the device/LAN if possible), never exposed to the LAN or VPN directly.
- Run the bridge's own security checklist (Part G, Round 5 N-series) and do a self-assessment with Kali against **your own** router and Tiiny: nmap the router from LAN and VPN, confirm only intended ports, verify `401`s without a token, check TLS with testssl.sh. Record results in `go-bridge/security-selftest.md`.
- Report the vendor issues responsibly to Tiiny (coordinated disclosure), and do not publish exploit details in this public repo.

### Suggested order
J9 (secure your own setup first) → J1 (client setup) → J2 (nmap + nuclei + testssl parsers first) → J3 (reports) → J8 (engagement isolation) → J4 (offline CVE/KEV/ATT&CK) → J5 (blue team) → J7 (MCP, read-only) → J6 (CTF/training).

---

## Part K — No vulnerability left in the repo, ever (cleanup + prevention)

Enforces AGENTS.md invariant 12. The repo is **public** (`github.com/4r04x4t/tiinybridgedevice`), so anything committed is already public and must be treated as leaked once pushed. Two jobs: clean what is already there, and make it impossible to add more.

### K1 — Remove the exploit material already in the tree ★ (do first)
`go-bridge/tiiny-discovery.md` (~lines 143–190) currently contains, in plain text:
- the OpenWebUI **default admin credentials** (`admin@localhost` / `admin`) and the exact sign-in request;
- a **ready-to-run RCE payload** for the tool-creation endpoint (the JSON with embedded code and the retrieval path);
- the in-container Ollama install bypass commands.

Action:
1. Rewrite that section to describe the issues **by effect only**: "OpenWebUI 0.11.4 on `:9891` ships with well-known default admin credentials and an authenticated RCE in its tool-creation endpoint; the bridge mitigates by rotating the admin password (G-BLOCK 3) and restricting `:9891` to the bridge." No credentials, no payload, no copy-paste commands.
2. Keep the operational facts the bridge needs (that port `:9891` hosts OpenWebUI/Ollama, the routes used) without the attack recipe.
3. Because it was committed, the secret/payload is in git history: **scrub history** (`git filter-repo` or BFG) for that file's sensitive lines, force-push, and rotate anything real. The owner decides and runs the force-push; the coder prepares the exact commands and a backup first. Note: a public repo may already be cloned/forked/cached — treat the default creds as burned and ensure the bridge no longer relies on them.
4. Report the OpenWebUI issues to Tiiny/OpenWebUI via coordinated disclosure; do not publish the PoC anywhere in this repo.

### K2 — Secret and exploit scanning in the pipeline
- **Pre-commit hook** (`scripts/preflight-secrets.sh`, POSIX shell, no Python): block a commit whose staged diff matches high-signal patterns — private keys (`BEGIN … PRIVATE KEY`), `AKIA`/`ghp_`/`xoxb-`/bearer-looking tokens, `password":"…"` with a real value, known default-cred strings, and an exploit-content denylist (`convert … RCE`, embedded-code tool payloads, `admin@localhost`). Allow a reviewed exception via an explicit marker.
- **CI check** (GitHub Actions, part of H6): run the same scan plus a maintained secret scanner (gitleaks) on the full history; fail the build on a hit. No Python steps.
- **`.gitignore` hardening:** ensure `*.env`, `secrets.env`, `*.key`, `*.pem`, `state.json`, engagement workspaces (Part J8), and `go-bridge/tiiny-bridge*` are ignored; add a test that none are tracked.

### K3 — Secure defaults, so there is no shipped vulnerability
A vulnerability is not only a secret; an insecure default is one too. These must be the committed defaults (ties to Part G / Round 5):
- Auth required on any non-loopback bind (G-BLOCK 1); no `/tmp` binary override (G-BLOCK 2); secrets out of the init script (G-BLOCK 3).
- Constant-time token compare, admin-from-LAN-only, JSON body cap, server timeouts (N3/N5/N6).
- SSRF allowlist on every URL fetcher (web tools, research, pull-url): deny RFC1918/loopback/link-local/metadata IPs by default.
- Example configs (`codex-config.example.toml`, `tgcloud-bot/*`, `*.openwrt`) ship **placeholders only** (`CHANGE_ME`), never a real token; a test asserts no example file contains a value that looks like a live secret.
- TLS: self-signed only as a clearly-labelled fallback; show the fingerprint for pinning (N7).

### K4 — Ongoing hygiene
- Run `/security-review` (the available skill) and `go vet` / `govulncheck` (Go stdlib advisory DB, no deps added) in CI; triage any `govulncheck` finding before release.
- Keep a `SECURITY.md`: how to report a vulnerability in the bridge, the coordinated-disclosure stance for device issues, and the "no PoC in this repo" rule.
- Every PR description states whether it changes an auth/network/secret path; those PRs get the security-review skill run before merge.
- When documenting a newly found device weakness: effect + impact + mitigation only, reference a CVE if one exists, never a working exploit.

### Definition of Done for Part K
- `tiiny-discovery.md` holds no credentials, payloads, or copy-paste exploit commands (K1), and history is scrubbed of them.
- The pre-commit hook and CI secret/exploit scan are active and pass on a clean tree (K2).
- All example/config files contain only placeholders; a test enforces it (K3).
- `SECURITY.md` exists (K4). `CHANGELOG.md` notes the doc sanitisation under "Security".

### Order
K1 (now — it is live exploit material in a public repo) → K3 (secure defaults, overlaps Part G) → K2 (scanners + hook) → K4 (SECURITY.md + CI advisories).

---

## Part L — New Telegram ideas (beyond Round 3 and Part E)

Only items not already covered by T0–T9, S1–S5 and E-TG-1…10.

### L-TG-1 — Telegram as the second factor for dangerous actions ★
When someone triggers a risky action from the WebUI, CLI or API (factory reset, flash, token rotation, VPN peer add, Wi-Fi change, power off, history scrub), the bridge sends an **approval request** to the admin chat with [Approve]/[Deny] buttons and a 2-minute expiry. The action runs only after approval. This gives a 2FA layer without any extra app, and the audit log (L5) records who approved. Fall back to the local confirm flow when Telegram is unreachable, never silently skip.

### L-TG-2 — Live status message (pinned dashboard)
One pinned message per admin chat that the bot keeps **editing** (e.g. every 60 s, only when values change): device online (USB/Wi-Fi), loaded model, NPU/RAM, queue depth, tokens today, last error, uptime. No chat spam, always current at the top of the chat. Buttons under it: [Refresh] [Models] [Logs].

### L-TG-3 — Actionable alerts
Every alert (T7) carries buttons that fix the problem in one tap: "OpenWebUI down" → [Start it]; "model unloaded by watchdog" → [Reload]; "device unreachable" → [Retry probe] [Switch to Wi-Fi]; "auth failures from 192.168.1.x" → [Block IP 1h]. Buttons reuse the admin role check and L-TG-1 approval where risky.

### L-TG-4 — Inline mode (use the bot in any chat)
Enable Telegram inline mode: typing `@yourbot question` in **any** chat (with family, colleagues) shows the local model's answer as a result you can send. Also `@yourbot tr:en text` for quick translation and `@yourbot img: prompt` for an image. Only whitelisted users can use it; results expire quickly; nothing is logged by default.

### L-TG-5 — Forward-to-process
Forward any message, voice note, photo or document to the bot and choose from buttons: [Summarize] [Translate] [Extract tasks] [Explain] [Save to Vault] [Reply draft]. It turns the bot into a universal "process this" target from any Telegram chat or channel.

### L-TG-6 — Groups and forum topics
- **Group mode:** the bot answers only when mentioned or replied to, with per-group model, system prompt and quota.
- **Forum topics as workspaces:** one topic per project or engagement (ties to Part J8): each topic has its own conversation memory, Vault collection and preset. A "security" topic can enforce X-EGRESS rules.
- **Team use:** shared group for a small office (H3 #29) with roles inherited from the whitelist.

### L-TG-7 — Reminders, schedules and watchers
- `/remind 18:00 check the pull` and natural-language reminders parsed by the model ("remind me tomorrow morning to rotate the token").
- `/watch <url|feed|repo>`: night-queue job checks a page, RSS feed, GitHub releases (e.g. a new Tiiny OS or OpenWebUI version, new HF model quant) and sends a summary when something changes.
- `/every monday 08:00 benchmark` for recurring jobs (V2 scheduled jobs, Part D).

### L-TG-8 — Quick-reply keyboard and saved prompts
A persistent reply keyboard with the 6–8 most used actions (Ask, Voice, Image, Status, Models, Research). `/save <name>` stores the last prompt as a template, `/p <name>` reruns it; templates can take arguments (`/p review <paste>`).

### L-TG-9 — Feedback loop for model quality
Under every answer: 👍/👎 reaction buttons and [Retry with other model]. Ratings are stored per model and preset, feed the Part D leaderboard and help choose defaults. Optional `/compare <prompt>` sends the same prompt to two models and lets you vote.

### L-TG-10 — Location and context-aware answers
Share a location (opt-in) for weather-free local context (time zone, language, nearby saved places from Vault). Share a contact or a calendar file (`.ics`) to extract events into reminders. All local, nothing forwarded.

### L-TG-11 — Encrypted off-box backup through Telegram
The router has little flash and Telegram has free file storage. Daily config export (P15) **encrypted with a key that never leaves your devices** (e.g. age/AES with a passphrase held by you) sent as a document to a private chat. Restore by sending the file back with `/restore` + L-TG-1 approval. Never send unencrypted secrets (B6, invariant 12).

### L-TG-12 — Audit and activity channel
Optional private Telegram channel where the bot posts a compact audit stream (logins, admin actions, approvals, new tokens, failures). Read-only history you can search on your phone; complements the off-box logs (L3). Secrets and prompt contents never included.

### L-TG-13 — Onboarding via deep links
`t.me/yourbot?start=<one-time-code>` links generated in the WebUI: opening it adds a new family member or teammate to the whitelist with a chosen role and quota, without typing numeric user IDs. Codes are single-use and expire in 15 minutes.

### L-TG-14 — Hands-free voice mode
`/voice on`: every voice note gets a voice reply (ASR → LLM → TTS, F2), keeping conversation memory; ideal while driving or cooking. Shorter answers preset for voice, auto-detect language (HU/EN).

### Suggested order
L-TG-1 (2FA approvals — security value) → L-TG-3 (actionable alerts) → L-TG-2 (live status) → L-TG-5 (forward-to-process) → L-TG-13 (deep-link onboarding) → L-TG-8 → L-TG-14 → L-TG-6 → L-TG-7 → L-TG-9 → L-TG-4 → L-TG-11 → L-TG-12 → L-TG-10.
Same invariants as everywhere: command table, roles, no secrets in chats, bounded memory, async delivery for long work, no Python.

---

## Part M — Wi-Fi: research findings and extension proposals

Two different Wi-Fi worlds meet in the bridge, and both are thin today:
1. **Router Wi-Fi** (the OpenWrt router running the bridge, e.g. TL-WR1043ND v1: 2.4 GHz 802.11n only, ath9k, 3×3, ~24.9 MB RAM).
2. **Tiiny Wi-Fi** (the Tiiny device joining a network, used as a fallback/alternative to the USB link, controlled through `wifi.api.tiiny` → `/api/v1/sys/wifi/*`).

### Current state (verified in code, 2026-12-09)
- `handleRouterWifi` (`router_admin.go` ~320): only **on/off of `radio0`** via `uci` + `wifi reload` + `wpad` enable/disable. All `exec` errors are ignored (`_ = exec.Command(...).Run()`), so a failed change still reports success. No SSID, encryption, channel, client list, guest network, or schedule. Firmware may lack Wi-Fi entirely (`KEEP_WIFI` in `build-openwrt-wr1043nd-v1.sh`, default `1`).
- Tiiny Wi-Fi: a transparent proxy `/manage/wifi/*` → `/api/v1/sys/wifi/*`. Known calls: `connection_status`, `wifi_list` (scan), `wifi_connect` (`wifi_name`, `password`). The WebUI has status/scan/connect; Telegram has `/wifi_status`, `/wifi_scan`, `/wifi_connect <ssid>|<pw>`.
- **Security issue:** `/wifi_connect <ssid>|<password>` puts the Wi-Fi password in the Telegram chat history (stored on Telegram servers, synced to every device). Violates AGENTS.md invariant 12 spirit (B6-class leak).
- Failover (`watchdog.go`): USB preferred, Wi-Fi used when USB fails; switches immediately on each probe result. **No hysteresis/flap protection**, no failback delay, no per-link quality metric, no notification of switches (beyond logs).
- Related items already proposed elsewhere (collected here so nothing is lost): G-BLOCK 6–7 (relay bind + firewall), N5 (CIDR/admin-from-LAN), N9 (WireGuard QR/peers), N11 (reachability self-test), F9 (multi-device), H3 #33 (field/offline deployments), L-TG-3 (actionable alert "Switch to Wi-Fi"), Part C L4 (failover counters), P11/T7 (failover alerts).

### WF1 — Fix correctness of the existing router Wi-Fi switch ★ (small, first)
- Check every `exec` result; on failure return a normalized error with the failing step and roll back (`uci revert wireless`).
- Report the **real** state after the change (`iwinfo`/`ubus call network.wireless status`), not the intended one.
- Single helper `runUCI(steps...)` used by Wi-Fi, VPN and other `uci` users (AGENTS.md §3.3).
- Admin scope + LAN-only (N2/N5) + L-TG-1 approval for disabling the radio remotely (you can lock yourself out).

### WF2 — Remove the Wi-Fi password leak from Telegram ★
- `/wifi_connect` asks for the password in a **separate step** and the bot **deletes the user's password message** immediately after reading it (`deleteMessage`), then confirms without echoing it.
- Better: offer "connect to a saved network" ([buttons] from a list of SSIDs stored encrypted on the bridge), or a one-time WebUI link to type the password there.
- Never log the password; redact it in L1/L5 logs; add a test.

### WF3 — Router access-point management (for builds with Wi-Fi)
Full but minimal AP control through `uci` (`/router/wifi` extended, WebUI card, Telegram, CLI):
- SSID, hidden SSID on/off, encryption (WPA2-PSK default; WPA3-SAE / mixed only if the installed `wpad` variant supports it — detect, do not assume), passphrase change (min length, strength hint).
- Channel (auto / 1 / 6 / 11), channel width (20 MHz recommended in busy 2.4 GHz areas), TX power, country code (legal requirement, default `HU` unless set).
- **Client list:** associated stations with MAC, signal (dBm), TX/RX rate, connected time, and DHCP hostname if available; [Kick] and [Block MAC] buttons.
- **Schedules:** Wi-Fi off at night / on at morning (cron via `uci` + bridge job runner V2), with an override button.
- **QR code** for joining the Wi-Fi (`WIFI:T:WPA;S:<ssid>;P:<pass>;;`) using `qr.go`, shown only on explicit click to admin users, never sent to Telegram unless explicitly requested (secret rule).

### WF4 — Guest / isolated network for AI access
- A separate SSID (`Tiiny-Guest`) on its own interface/zone with **client isolation**, reaching **only** the bridge port (and nothing else on the LAN), with a guest-scoped token or captive "enter code" page.
- Use case: visitors, a classroom (H3 #31), kiosk tablets (X-KIOSK), IoT devices (Home Assistant) — they get AI without touching your LAN.
- Bandwidth/connection limits per guest (`tc`/`nft` if available, otherwise per-token quota P9).

### WF5 — Smarter USB ↔ Wi-Fi failover for the Tiiny link ★
- **Hysteresis:** switch to Wi-Fi only after N consecutive USB failures (e.g. 3), switch back to USB only after M consecutive successes (e.g. 5) and a minimum dwell time (e.g. 60 s). Prevents flapping that breaks streams.
- **Quality-aware choice:** measure per-link latency and error rate (rolling window); prefer the healthier link, not just "USB first".
- **In-flight safety:** never switch the target of an active SSE stream mid-response; new requests go to the new link, existing ones finish or fail cleanly with a normalized error.
- **Visibility:** expose `active_transport`, last switch time, switch count, per-link RTT in `/health`, `/stats`, the dashboard, and Telegram alerts (with [Force USB]/[Force Wi-Fi]/[Auto] buttons). Counters feed L4 metrics.
- **Manual pinning:** `--transport auto|usb|wifi` and runtime `POST /router/transport` (admin) for debugging.
- Unit tests with a fake clock and scripted probe results (flap scenarios).

### WF6 — Tiiny Wi-Fi management (complete the proxy into a feature)
- Typed endpoints instead of raw proxy: `GET /router/tiiny-wifi/status`, `GET /router/tiiny-wifi/scan`, `POST /router/tiiny-wifi/connect`, `POST /router/tiiny-wifi/forget` (if the device supports it — discover the full `/api/v1/sys/wifi/*` set first, document it in `tiiny-interfaces.md`).
- Scan results rendered as a table: SSID, signal bars, security, channel; connect with a password field in the WebUI only (WF2).
- **Saved networks** on the bridge (encrypted at rest with a key from the secrets file), so the Tiiny can be moved between home/office/field and re-joined from a list.
- **Auto-rejoin:** if the Tiiny Wi-Fi drops and USB is also down, retry the last known network with backoff and alert.
- Show the Tiiny's Wi-Fi IP and make `--wifi-ip` optional by **auto-discovering** it after connect (reuse `discoverTiinyDevices`).

### WF7 — Diagnostics and site survey
- `GET /router/wifi/survey`: router-side scan (`iwinfo radio0 scan`) of nearby networks with channel and signal → suggest the least crowded channel (2.4 GHz: 1/6/11 only).
- Link diagnostics for the Tiiny Wi-Fi path: RTT, jitter, packet loss (bridge-side ICMP/TCP probes, Go stdlib), throughput test by timing a small model call or a test endpoint.
- Interference hints (many APs on the same channel, weak signal < −70 dBm, 40 MHz width in a crowded band).
- Results in the WebUI "Network" tab, Telegram `/wifi_survey`, and the self-test report (N11/L7).

### WF8 — Wi-Fi as an offline field kit (ties to H3 #33)
- **Hotspot mode:** router acts as a standalone AP with DHCP for a field deployment (boat, cabin, event, classroom) when there is no upstream LAN. One preset (`/router/wifi/preset field`) that sets SSID, WPA2, DHCP range, and a local domain (`tiiny.lan`) so phones can open the WebUI directly.
- **Travel-router / client mode (WISP):** the router joins a hotel/venue Wi-Fi as a client (STA) and serves its own private AP for you + the Tiiny; the Tiiny stays on your private network. Requires `wpad` + client mode support — detect capabilities and show "not supported on this build" otherwise. Warn about RAM limits on the WR1043ND.
- Captive-portal detection for client mode (HTTP probe), with a hint to log in from a phone.

### WF9 — Security hardening for all Wi-Fi paths
- WPA2-PSK (AES/CCMP) minimum; disable WPS, TKIP and open networks unless explicitly a guest net with isolation.
- Strong passphrase generation (≥ 16 chars, Go `crypto/rand`), shown once.
- Management/admin UI never reachable from the guest SSID (zone + N5 CIDR rules).
- Rate-limit Wi-Fi config changes and require L-TG-1 approval for remote changes; audit every change (L5).
- No Wi-Fi passwords in logs, Telegram history, config exports (unless encrypted, L-TG-11), or the repo (invariant 12).

### WF10 — Alternative and future links
- **Ethernet to the Tiiny** (USB-Ethernet adapter) as a third transport in the failover list, with the same quality metrics (`--eth-ip`).
- **5 GHz / Wi-Fi 6 routers:** keep the code generic (`radioN`, band detection) so a newer OpenWrt router works without changes; document recommended hardware with more RAM.
- **Mesh / 802.11s or a second AP** for range: document-only unless there is demand.

### Suggested order (Part M)
WF1 (correctness) → WF2 (password leak) → WF5 (failover hysteresis + visibility) → WF6 (Tiiny Wi-Fi typed + saved networks) → WF3 (AP management + client list) → WF9 (hardening) → WF7 (survey/diagnostics) → WF4 (guest network) → WF8 (field kit / travel-router) → WF10.

---

## Master order across all parts (A–M)

Proposed sequence once the current running slice lands. Security and correctness first, then the everyday wins, then breadth.

1. **Security and hygiene:** Part K1 (exploit material out of the public repo) → Part G G-BLOCK 1–8 → Round 5 N1–N6 → Part K3/K2/K4.
2. **Unattended operation:** Part G G-AUTO → Round 6 bug fixes still open.
3. **Correctness fixes in Wi-Fi and Telegram:** WF1, WF2, WF5, Round 3 T0a–T0d, E-TG-9 (refactor + tests).
4. **UI foundation:** B1 (+ first modern-web-guidance run) → Part I theme → W1 navigation.
5. **Core features:** P1–P6 → Part C logging L1/L2/L4/L6 → Part D model testing M1/M4 → L-TG-1 (2FA approvals), L-TG-3, L-TG-2.
6. **Models and HuggingFace:** Part B H-WIDE-1 → 5 → 3 → 2 → 7 → 8 (H-WIDE-4 stays blocked unless a non-Python converter exists).
7. **Hardware use and pipelines:** Part F F3 → F1 → F2 → F5 → F7.
8. **Scenarios and integrations:** Part H ★ items (#1, #6, #12, #2, #19, #5, #29) → H5 building blocks.
9. **Wi-Fi breadth:** WF6 → WF3 → WF9 → WF7 → WF4 → WF8.
10. **Security tooling:** Part J J9 → J1 → J2 → J3 → J8 → J4 → J5 → J7 → J6.
11. **Telegram breadth:** Part E and Part L remaining items in their listed order.
12. **Everything else** in `EXTENSION-PROPOSAL.md` and Parts A/V, as demand shows.

---

## Part N — Telegram Serverless (tgcloud), redesigned from the official docs

Source: https://core.telegram.org/bots/serverless (read in full, 2026-12-09). Key platform facts:
- Layout: `tgcloud/schema.js`, `lib/`, `handlers/<update_type>.js` (e.g. `message.js`, `callback_query.js`, `inline_query.js`; missing file = update type ignored), `endpoints/<name>.js` → `POST /api/<name>` for the Mini App only (`ctx.initData` is platform-verified; invalid → `401` before code runs), `tasks/<name>.js`, config in `tgcloud.jsonc`.
- SDK (`import … from 'sdk'`): `db` (Drizzle-style SQLite, no foreign keys), `api.<BotApiMethod>()` (throws `BotApiError`), `fetch` (30 MB response cap), `cache` and `kv` (durable; values ≤ 64 KB JSON, TTL up to 30 days, `compareAndSwap`, `incr`), `tasks.enqueue(name, input, {delay|at})` (≤ 24 h delay, **at most once, no automatic retries**, no cancel), `InputFile`, `EndpointError`, `TaskError`. No npm, no filesystem.
- **Schedules:** `"schedules"` block in `tgcloud.jsonc` (5-field cron, **UTC**, skipped while the previous run is active, missed ticks are not made up; cannot be created from code).
- **No secrets/env mechanism is documented.** `tgcloud.jsonc` is deployed config, so no secrets there either.
- Webhook is platform-managed (`allowed_updates` derived from handlers). Update retry/dedupe behaviour is **not documented**; `ctx.update.update_id` is available.
- Monitoring: `npx tgcloud webhook` (pending count, last error), `npx tgcloud tasks` (queue, next schedule run); logs via `console.*` in `run` and the BotFather console.

### Current state of `tgcloud-bot/` (verified)
Only `handlers/message.js`, `endpoints/ask.js`, `endpoints/status.js`, `lib/bridge.js`, `schema.js`. `BRIDGE_URL` and `BRIDGE_AUTH_TOKEN` are **constants in committed source** (placeholders now, but the design forces the real token into deployed code). No `callback_query`, `inline_query`, tasks, schedules, retries, dedupe or offline handling. The bridge already has `POST /router/telegram/command` (S1 forwarder target exists).

### SV1 — Secrets in `kv`, set through the bot ★
Because the platform has no env/secrets feature: store `bridge_url` and `bridge_token` in `kv` under fixed keys. Set them with an admin-only `/setup` flow: the admin sends the token in a message, the bot stores it, **deletes that message** (`api.deleteMessage`), and confirms without echoing. Source code only has placeholders forever (AGENTS.md invariants 9 and 12). Optional: encrypt the value in `kv` with a key derived from a passphrase the admin enters once per deploy.

### SV2 — External watchdog for the bridge (the key self-healing piece) ★
The serverless bot runs **outside** the house, so it can notice when the router, the tunnel or the Tiiny is down — which the bridge cannot report about itself.
- `tgcloud.jsonc` schedule: `{"task": "bridge_health", "cron": "* * * * *", "enabled": true}` (every minute, UTC).
- `tasks/bridge_health.js`: `fetch(bridge_url + '/health')` with a short timeout; keep state in `kv` (`last_ok`, `fail_count`, `state`), using `compareAndSwap` to avoid races.
- State machine with hysteresis: after 3 failed minutes → alert "bridge unreachable" with buttons; on recovery → "back online after N min" + summary from `/health` (`last_error`, clock, OpenWebUI, model).
- Distinguish failures: DNS/tunnel error vs `401` (token rotated → ask admin to `/setup`) vs `5xx`/`clock_sane=false`/`openwebui_up=false` (bridge up, component down → offer a fix button).
- Daily digest schedule (`0 6 * * *` UTC ≈ 07:00/08:00 Budapest): uptime, failovers, usage.

### SV3 — Reliability: dedupe, retries, offline queue
- **Dedupe:** `kv.add('upd:' + update_id, 1, {ttl: 86400})`; if it already exists, drop the update (covers any platform redelivery).
- **Retries:** tasks never retry automatically, so wrap bridge calls in a task that re-enqueues itself with `{attempt, delay}` (exponential backoff: 30 s, 2 min, 10 min, 1 h), stopping after N attempts and telling the user.
- **Offline queue:** when the bridge is down, store the prompt in `db` (`pending_requests`), reply "Tiiny offline, I'll answer when it's back", and drain the queue from SV2 on recovery.
- **Long answers:** use the bridge's async delivery (`X-Tiiny-Telegram-Chat-ID`) so the serverless handler returns immediately and the bridge posts the result itself.

### SV4 — Full interactivity on serverless
- `handlers/callback_query.js`: the same button tables as the Go bot (forwarded to `/router/telegram/command` with the callback data), plus L-TG-1 approvals ([Approve]/[Deny] stored in `kv` with a 2-minute TTL).
- `handlers/inline_query.js`: L-TG-4 inline mode through the bridge.
- Handle `edited_message` and `message_reaction` (feedback L-TG-9) only if needed; each new handler file widens `allowed_updates`, so add them deliberately.

### SV5 — Mini App on tgcloud static hosting
Use `"static": {"source": "dist", "spa": true}` to host a small Mini App (dashboard, chat, models, approvals) at `https://app<app_id>.tgcloud.ai/`. It calls `endpoints/*` (`Telegram.WebApp.Serverless.call`), which are already `initData`-verified by the platform; endpoints then call the bridge with the `kv`-stored token. Reuse the Part I "Pastel Night" tokens. Apply `modern-web-guidance` first (AGENTS.md §3.1). JavaScript only, no build tooling beyond what tgcloud needs, no Python.

### SV6 — Data model (`schema.js`)
Tables: `allowed_users` (exists; add `role`, `quota`), `chat_settings` (model, preset, language, voice mode), `chat_history` (bounded per chat, pruned by a nightly schedule), `pending_requests` (SV3), `usage_log`, `alerts_state`. Use `migrate --dry-run` before every schema change; never delete columns, use `.deprecated()`.

### SV7 — Deploy and operations
- CI step (no secrets in repo): `npx tgcloud push` with `TGCLOUD_TOKEN` from the CI secret store; `npx tgcloud migrate --safe`; `npx tgcloud webhook sync`.
- Tests: `npx tgcloud run <module> <json5>` for handlers and tasks against a fake bridge URL.
- README checklist: tunnel (Cloudflare Tunnel / Tailscale Funnel) → bot create → `/setup` → whitelist → verify `bridge_health` in `npx tgcloud tasks`.

### Order
SV1 → SV2 → SV3 → SV4 → SV6 → SV7 → SV5.

---

## Part O — Stronger self-healing for the bridge

### Gaps found (verified in the current tree)
- **No panic recovery:** `recover()` appears nowhere, while the code starts many goroutines (`main.go`, `router_admin.go` ×5, `automation.go`, `hf_wide.go`, `telegram.go`, `telegram_ext.go`, `modeltest.go`, `https_dyndns.go`). One panic in any of them kills the whole process; procd then restarts it (respawn is unlimited since G-AUTO 1), but every in-flight stream, async job and model-test run is lost.
- **Tiiny token is never refreshed when it expires:** `ensureAuthFromRequest` only logs in when **no** token is stored, and only at startup with `--tiiny-password`. A stale token produces `401`s until restart.
- **It also tries the client's credential as the Tiiny password** (`ensureAuthFromRequest` → `loginWithPassword(cred)`), which sends client secrets to the Tiiny login endpoint. Remove this; use only the configured password.
- USB ↔ Wi-Fi failover has no hysteresis (Part M WF5).
- No external watchdog (now Part N SV2).
- Tests currently **fail** in the standard container command (`TestDonationAddressesMatchREADME` reads `../README.md`, but the AGENTS.md command mounts only `go-bridge/`). Fix the test (skip when the file is absent, or mount the repo root in the documented command).

### O1 — Supervisor for every background loop ★
One helper `b.goSafe(name, fn)` that every goroutine uses: `defer recover()`, logs the panic with stack (L1), increments a counter (L4), and for long-lived loops **restarts** the loop with backoff (1 s → 5 min). Short jobs (async Telegram, model tests, pulls) mark the job failed and notify the user instead of crashing the process. Also wrap HTTP handlers with a recovery middleware returning a normalized `500`.

### O2 — Component health registry and repair actions ★
A table of components, each with `probe()` and `repair()`:

| Component | Probe | Automatic repair |
|---|---|---|
| Tiiny link | `/health` probe on USB and Wi-Fi | failover with hysteresis (WF5), re-discover device IP |
| Tiiny auth | any upstream `401` | re-login once with the configured password, backoff on failure |
| Pinned model | `/api/v1/models` running list | `start`, then `unload_all` → `start` (existing watchdog) |
| OpenWebUI/Ollama | `:9891` probe | `webapp/start`, readiness poll (single-flight) |
| Clock | `clock_sane` | resync from Tiiny `Date` header / NTP |
| DynDNS | last update result | retry with backoff |
| Telegram polling | last successful `getUpdates` | restart the loop, re-register webhook |
| Memory | RSS vs `GOMEMLIMIT` | drop caches/rings, cancel lowest-priority jobs, `debug.FreeOSMemory()` |
| Disk/tmpfs | free `/tmp` | clean temp files, refuse uploads |

A loop runs probes on a schedule, applies repairs with a **budget** (max N repairs per component per hour, then escalate), records each attempt in the audit log, and sends one Telegram alert per incident (not per attempt). `/health` and `/router/selftest` show each component's state, last repair and the result.

### O3 — Circuit breakers and degraded modes
- Per-upstream circuit breaker (closed → open after N failures → half-open probe): stop hammering a dead Tiiny or OpenWebUI, answer fast with a clear `503`, and recover automatically.
- **Degraded modes:** NPU down → route to a small Ollama model (P8) with a header and a notice; OpenWebUI down → keep NPU features working; internet down → web tools off, X-EGRESS on, clear banner.

### O4 — Safe state and restart hygiene
- Persist only small, important state (pinned model, settings, job registry summaries) atomically and debounced, so after a crash the bridge resumes the same configuration.
- Graceful shutdown on `SIGTERM`: stop accepting, let streams finish up to N seconds, persist state, close.
- Startup self-test that logs a single readiness line and alerts if something stays red after the boot window.

### O5 — Crash forensics
- On panic: write the last ring-buffer lines + stack to a small crash file (`/tmp` or forwarded off-box) and send it via Telegram on next start (redacted, L7 report format).
- Crash-loop detection: if the process restarted ≥ 3 times in 10 minutes, start in **safe mode** (no optional features: web tools, automations, pipelines off) and alert.

### Order
O1 → fix the failing test → O2 (auth refresh + remove client-credential login first) → O3 → O5 → O4.

---

## Part P — How any LLM can help improve the bridge

Two directions: LLMs that **develop** the bridge, and LLMs that **operate/repair** it at runtime.

### P-DEV — Making any coding LLM effective and safe on this repo
- **One entry point:** `AGENTS.md` already works for all agents. Add symlinks/pointers that other tools read: `CLAUDE.md`, `GEMINI.md`, `.cursorrules`/`.cursor/rules`, `.github/copilot-instructions.md`, `CONVENTIONS.md` (Aider) → all point to `AGENTS.md` so every tool gets the same rules (no Python, no vulnerabilities, stdlib only, verify steps).
- **Task cards:** `docs/tasks/<ID>.md` per proposal item with goal, files, Definition of Done, test command. Agents pick one card, do it, tick it in a `docs/tasks/STATUS.md` table. This replaces reading two 900-line proposal files.
- **Machine-checkable gates:** one `scripts/verify.sh` that runs vet, tests, MIPS build + size budget, `preflight-secrets.sh`, `bash -n` on scripts, and a "no Python" check (`git ls-files '*.py'` must be empty, no `python` in scripts). Every agent must run it before a commit; CI runs the same.
- **Golden fake upstream:** a reusable `fakeTiiny` + fake Telegram + fake OpenWebUI for tests, so agents can verify behaviour without hardware.
- **Review loop:** after each slice, a second LLM (different vendor if possible) reviews the diff with `/code-review` or `/security-review` using only the diff and AGENTS.md, not the author's summary.
- **Local model as a helper:** the bridge's own MCP server gives coding agents `model_test`, `logs`, `selftest` and `hf_resolve` tools, so an agent can check its change against the live device read-only.

### P-OPS — LLM-assisted operations and repair at runtime
- **Diagnose:** `/router/logs/report` (exists) + `/health` + recent audit events → the local Tiiny model (or an external agent over MCP) gets a structured incident summary and proposes the likely cause and fix in plain language (Telegram `/diagnose`).
- **Act only from an allowlist:** the LLM may choose only from O2 repair actions (re-login, restart OpenWebUI, reload model, switch transport, clear caches, restart a loop). No shell, no arbitrary commands, no config writes beyond those actions. Risky actions require L-TG-1 approval. Every action is audited.
- **Runbooks as data:** `docs/runbooks/*.md` (symptom → checks → allowed actions) loaded into Vault, so the model's advice cites the runbook instead of guessing.
- **Learning loop:** after an incident, the model drafts a short post-incident note (cause, fix, prevention) for the owner to approve; approved notes become new runbook entries and, when code is needed, new task cards for P-DEV.
- **Never self-modify code or config autonomously:** code changes always go through a human-reviewed commit (invariant 12 and the security rules).

---

## Part Q — Making model use stronger, whatever the client

Goal: every client (Codex, Claude Code, OpenCode, WebUI, Telegram, MCP, Home Assistant, scripts) gets better answers from the same local models, without each client implementing tricks.

### Q1 — Smart routing per request ★
A routing table chooses the model per request: task type (classified by a tiny CPU model, F1), context length, required capability (vision, tools, JSON, embeddings), latency budget, and the caller's token scope. Clients can still force a model; the alias `tiiny-auto` uses the router. Response header `X-Tiiny-Served-By` shows the choice.

### Q2 — Prompt and parameter presets per model ★
Each model gets a profile: correct chat template quirks, best default temperature/top-p, max useful context, stop sequences, whether it supports system prompts or tool calls natively, reasoning on/off. The bridge applies the profile automatically so every client gets the tuned settings (presets exist via `/router/presets`; connect them to models). Profiles are filled from Part D benchmark results.

### Q3 — Tool calling for models that are weak at it
- Normalise tool-call formats across NPU/Ollama models (OpenAI `tool_calls` ↔ Anthropic `tool_use` ↔ text-JSON fallbacks).
- **Repair loop:** if a model emits invalid tool JSON, the bridge retries once with an error hint (X-JSON).
- **Tool emulation:** for models without native tool support, inject a strict JSON tool protocol in the system prompt and parse the reply.

### Q4 — Structured output everywhere
`response_format: json_schema` honoured for every model: schema-guided prompting, validation, one repair retry, and (for llama.cpp/Ollama) grammar-constrained decoding where available. Clients get valid JSON or a clear error.

### Q5 — Context management
- Automatic summarisation of old turns when a conversation exceeds the model's useful context (instead of hard truncation), with the summary cached per conversation.
- Retrieval instead of stuffing: long documents go to Vault and only relevant chunks are injected (F3 RAG, `X-Tiiny-RAG`).
- Prompt caching: reuse KV-cache/prefix where the runtime supports it (Ollama `keep_alive`, identical system prompts), and keep frequently used models warm (F7).

### Q6 — Quality boosters (opt-in per request or preset)
- **Self-check:** a second pass that checks the answer against the question (and sources, for RAG) and fixes obvious errors.
- **Best-of-N** for short critical answers (pick by a judge model or by tests for code).
- **Speculative decoding** with a small draft model on llama.cpp where supported (H-WIDE-6).
- **Grounding with web/Vault** with citations (R-series), and "I don't know" encouraged in presets.
- Each booster reports its extra latency; off by default for interactive chat.

### Q7 — Coding-specific strengthening
- FIM endpoint (X-FIM) for autocomplete; a code-tuned preset; repository-aware context through MCP `code_search` (H1 #5).
- Test-driven verify loop for agents: model proposes a patch → agent runs tests → failures fed back (the agent drives; the bridge supplies fast local inference and the tools).

### Q8 — Measure and keep improving
- Every answer can carry feedback (👍/👎 L-TG-9, WebUI buttons); store per model + preset + task type.
- Weekly model-test regression (Part D) and an automatic suggestion: "for coding, Qwen3.5-9B with preset X beat the current default on 7/10 prompts — switch?" (owner approves).

### Order
Q2 → Q1 → Q4 → Q3 → Q5 → Q7 → Q6 → Q8.

---

## Implementation status (checked 2026-12-09, current working tree)

**Committed (20 commits on `main`, not pushed to `origin`):** G-BLOCK 1–8, G-AUTO 1/2/3/10, K1 (exploit removed from the tree), K2 (`preflight-secrets.sh`, `.gitignore`), K3 (example/doc secret test), K4 (`SECURITY.md`), MIPS build fix.
- **Note on K1:** the default credentials and payload are **still in git history** (`git log -S` finds commit `d24cdfb`). History scrub + force-push is still the owner's step, before pushing anything.

**Present but uncommitted (15 modified files, ~1,300 added lines, 9 new files):** routes and code exist for P1/B3 (`resolveInferenceTarget`), L2 (`/router/logs/stream`, `/router/logs/level`, `/router/logs/report`), P10 (`/metrics` in `main.go`), L5 (`/router/audit`), Part D model testing (`modeltest.go`, `/router/modeltest`), F2/F1/F3 parts (`pipelines.go`: `/router/pipelines`, `applyComputePlan`, `injectVaultRAGIfRequested`), H-WIDE-1/2/3/5/7 (`hf_wide.go`: `/router/hf/resolve`, `/compatible`, `/ollama/pull-url`, `/ollama/sharded`, `/ollama/upload`, `/router/models/library`), V2/V3 (`automation.go`: `/router/presets`, `/router/webhooks`, `/v1/batch`), WF5b (`/router/transport`), S1 (`/router/telegram/command`), D1 (`project_info.go`, `/router/about`), Part I theme (`pastel-night` in `webui.html`), T1/WF2 parts (`telegram_ext.go`), `webui-guidance.md`, `.github/FUNDING.yml`, `testdata/`.
- **Tests: FAIL** — `TestDonationAddressesMatchREADME` (reads `../README.md`, not mounted in the documented podman command). `go vet` clean, coverage 37.3 %, MIPS softfloat binary 8.19 MB.
- Not verified on hardware; presence of a route ≠ feature done. Each needs review and its own commit.

**Not found in the code yet:** P2 single-flight/backoff for OpenWebUI start (B4), P4 quirk table, P7 unified `/v1/models` with `owned_by`, P8 fallback chain, P9 quotas/rate limits, P13 rerank, P15 config export/import, L1 levelled structured logging, L6 request IDs, T2 streaming edits/typing, T4 `parse_mode`, T6 `setMyCommands`, N3b token management endpoint, N6 CSP headers, L-TG-1 Telegram approvals, WF5 hysteresis, X-FIM, R1 research engine, panic recovery (O1), Tiiny token refresh on `401` (O2), all of Part N (serverless), Part J (security tooling), Part M WF1/WF3/WF4/WF6–WF10.
