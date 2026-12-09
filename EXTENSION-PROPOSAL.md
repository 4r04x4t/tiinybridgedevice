# Extension Proposal — Handoff Brief for a Coding LLM

> **Start here:** read "Round 4 → H — Handoff readiness" at the end of this file first; it contains the verified baseline, git workflow, risky hotspots, environment facts, and Definition of Done. Then follow "Updated global order".

Read `AGENTS.md` first and follow it (stdlib-only Go, no `Client.Timeout` on streaming clients, never buffer uploads, OpenAI error shape, English docs, `CHANGELOG.md` `[Unreleased]` entry per change, build check from AGENTS.md §5).
Source of truth for observed behaviour: `go-bridge/tiiny-discovery.md` ("Gaps and Implementation Order", "Observed Limitations", "Recommended Improvements").

> Note: the working tree has uncommitted edits in `go-bridge/{hf_ollama,logbuf,main,main_test,router_admin,telegram}.go`, `go-bridge/webui.html` and a new `go-bridge/cli.go`. Inspect `git diff` before starting and do not overwrite them.

Deliver each item as a separate small commit. Priority order:

## P1 — Universal `hf.co/` routing on `/v1`
- **Goal:** Clients use one `base_url`; requests whose `model` starts with `hf.co/` on `/v1/chat/completions` and `/v1/responses` go to the OpenWebUI Ollama endpoint (`172.27.3.45:9891/ollama/v1`) instead of the NPU backend.
- **Where:** `go-bridge/main.go` (chat/responses handlers), `go-bridge/hf_ollama.go`.
- **How:** Peek the model field without buffering beyond the JSON body already read; use a table of `prefix → upstream` so future backends are one map entry. Keep SSE pass-through and error normalization.
- **Done when:** `curl /v1/chat/completions -d '{"model":"hf.co/…",…}'` streams from Ollama; non-`hf.co/` models unchanged; unit test in `main_test.go` for the dispatch table.

## P2 — Auto-start `wa-openwebui` on demand
- **Goal:** On `openwebui_unreachable`, call `POST /api/v1/webapp/start` with `{"app_container_name":"wa-openwebui"}`, poll readiness (bounded, e.g. 60 s), retry once.
- **Where:** `go-bridge/hf_ollama.go`; reuse `callDevice`.
- **Done when:** Stopped container + request ⇒ success after warm-up; second failure returns normalized `503` with a clear message. Guard against concurrent start storms (single-flight via `sync.Mutex`/channel).

## P3 — Memory-fit preflight for GGUF pulls
- **Goal:** Before an `hf.co/` pull, query HF file sizes (`/api/models/{repo}` siblings) and reject with a normalized `400` when the chosen quant exceeds ~30 GB host RAM (configurable flag, e.g. `--ollama-max-model-gb`). Also detect sharded GGUF repos (`-0000x-of-0000y.gguf`) and return an explanatory error pointing to the merge workflow.
- **Where:** `go-bridge/hf_ollama.go`.
- **Done when:** 120B pull fails fast with a readable message instead of a late `HTTP 500`.

## P3b — Sharded GGUF support
- **Problem:** Ollama's `hf.co/` registry rejects repos that only contain split GGUF files (`*-00001-of-0000N.gguf`) with `400: This repository only contains sharded GGUF files`.
- **Goal:** Let users pull sharded models anyway by merging the shards into one GGUF and registering it with Ollama.
- **Where:** new `go-bridge/hf_shards.go`; endpoints `POST /router/hf/ollama/sharded` (start job) and `GET /router/hf/ollama/sharded/status`; reuse helpers in `go-bridge/hf_ollama.go`.
- **How:**
  1. Detect shards from the HF siblings list (regex `-(\d{5})-of-(\d{5})\.gguf$`), group them by quant, and verify the set is complete.
  2. Never download or merge on the OpenWrt router (24.9 MB RAM). The work must run on the Tiiny host, inside or next to `wa-openwebui`: either via the native webapp/container exec API if one is discovered, or by documenting a host-side script (`scripts/gguf-merge-import.sh`) that downloads the shards, runs `llama-gguf-split --merge`, writes a `Modelfile` (`FROM ./merged.gguf`), and calls `ollama create hf.co-<owner>-<repo>:<quant>`.
  3. The bridge only orchestrates and reports progress (job state map with a mutex); it streams nothing large through itself.
  4. Run the P3 memory-fit check on the summed shard size before starting.
  5. Clean up the shard files after a successful merge, and also after a failure.
- **Done when:** A known sharded repo (e.g. a 2–3 shard `Q4_K_M` under ~30 GB) appears in `/ollama/api/tags` and answers through `/v1/chat/completions`. Incomplete shard sets and oversize models return normalized `400` errors. Unit tests cover shard detection and grouping.

## P4 — Upstream quirk adapters (table-driven)
- TTS: strip `voice` for Base TTS models (`Qwen3-TTS-*-Base`, list in a map).
- Video: normalize `POST /v1/videos/generations` → `POST /v1/videos`; normalize job status for polling.
- ASR: multipart auto-load peeking only the first 4 KB, streaming the rest (AGENTS.md invariant 4).
- **Where:** new `go-bridge/quirks.go` with a per-model/per-route rewrite table; call from existing handlers.
- **Done when:** each quirk has a unit test; no request body is fully buffered for multipart.

## P5 — WebUI additions (`go-bridge/webui.html`)
- HF import panel: toolkit list, URL inspect, import, live status/events (uses existing `/router/hf/import/*`). On `CONVERTER_BASE_MODEL_VERSION_MISMATCH`, show the required base model and a delete/re-download button.
- `hf.co/` model list with Delete and Quick Test buttons.
- Video job list with polling.
- Keep it single-file, no external CDN (offline routers).

## P6 — Router robustness (OpenWrt, 24.9 MB RAM)
- `/router/upload-sysupgrade`: refuse with a clear error if free `/tmp` < image size + margin; document the "stop bridge, drop caches" procedure in the response.
- Startup: if system clock is before the build date, log a warning and expose it in `/router/info` (offline routers boot at 2023-04-27).
- Offline mode: make `/router/hf/search` and Vault KB return a normalized `503 offline_no_dns` instead of raw resolver errors.

## Out of scope / do not do
- Do not replace the native HF import facade (`go-bridge/hf_import.go`) or route through store-only `/download`.
- No third-party Go modules, no global HTTP client timeouts, no committed binaries, no secrets.

## Verification per commit
```sh
cd go-bridge && CGO_ENABLED=0 go build -ldflags="-s -w" -o tiiny-bridge . 2>&1 | tail -n 20
go test ./... 2>&1 | tail -n 20
./tiiny-bridge --help 2>&1 | head -n 15
```
Update `CHANGELOG.md` `[Unreleased]` and the relevant section of `go-bridge/tiiny-discovery.md` when behaviour changes.

---

# Round 2 — Further Extensions (from a codebase survey)

Survey facts (2026-12-09): ~10.3k lines Go + `webui.html` (1,553 lines, ~40 sections on one page). Present: `--bridge-token`, `--client-tokens`, `/stats`, `/router/logs` (polled), watchdog, MCP, Telegram, webtools. Absent: Prometheus metrics, per-client rate limits/quotas, audit log, SSE log streaming, dark mode, PWA manifest, rerank endpoint, config export/import, model fallback chain.

## Backend

### P7 — Unified model catalog on `GET /v1/models`
Merge NPU models, downloaded models and Ollama `hf.co/` tags into one OpenAI-style list with an `owned_by` field (`tiiny-npu`, `ollama`). Cache for ~10 s. Clients (Codex, OpenCode, OpenWebUI) then see every runnable model automatically. Pairs with P1.

### P8 — Fallback routing chain
New flag `--fallback-chain "Qwen/Qwen3-Coder-Next>hf.co/…:Q4_K_M"`. When the NPU model is busy (`529` retries exhausted), unloading, or out of memory, retry once on the next model and add a header `X-Tiiny-Served-By`. The chain is table-driven; streaming is only retried before the first byte has been sent.

### P9 — Per-client quotas and rate limits
Extend `--client-tokens` with optional limits, e.g. `codex=tok1:rpm=30:tpd=200000`. Use a token bucket in memory (bounded map, router RAM). When a limit is hit, return a normalized `429 rate_limit_error`. Show per-client usage in `/stats`.

### P10 — Observability
- `GET /metrics` in Prometheus text format, hand-written with no dependencies: requests by route/status/client, latency histogram, tokens in/out, upstream failovers (USB ↔ Wi-Fi), watchdog restarts.
- An optional audit ring buffer: who called which model and when, without prompt contents by default. A `--audit-prompts` flag enables storing prompts, with a privacy note.
- `GET /router/logs/stream` (SSE) as a replacement for WebUI polling. Reuse `logbuf.go`.

### P11 — Health alerts to Telegram
Push a message (reusing `telegram.go`) when the device goes down, a failover happens, the watchdog restarts a model, NPU temperature/RAM crosses a threshold, or an HF import finishes or fails. Rate-limit alerts to avoid spam.

### P12 — Request queue with visibility
Instead of returning `529` to clients right away, keep a small FIFO queue (max N, max wait). Expose its depth in `/stats`, the WebUI and the Telegram `/status` command. Streaming clients receive SSE comment keep-alives while they wait.

### P13 — Rerank and RAG helpers
- `POST /v1/rerank` (Cohere/Jina-compatible shape) on top of embeddings: cosine similarity computed in the bridge for small batches.
- An MCP tool `vault_search`: embed the query, then search Vault KB (`/manage/vault/kb/*`), so agents can use the Tiiny knowledge base.

### P14 — MCP expansion (`mcp.go`)
Add tools: `list_models`, `load_model`/`unload_model`, `hf_import`, `generate_image`, `transcribe`, `device_status`. Add MCP `resources` for the model list and logs. Each tool maps to an existing handler; there is no new logic.

### P15 — Config backup and restore
`GET /router/config/export` returns a JSON file with flags, model map, client tokens, Telegram and VPN settings. Secrets are redacted unless `?include_secrets=1` is passed together with the bridge token. `POST /router/config/import` validates the file, then applies it. This makes a reflash of the WR1043ND painless.

### P16 — Compatibility test suite
Extend `test_bridge.sh` and Go tests with golden fixtures for: tool calling (`tool_calls` round trip through `/v1/responses` and Anthropic `/messages`), `response_format: json_schema`, streaming usage chunks, and error normalization for every route in the dispatch table. Run it as a `make check` target.

## WebUI (`webui.html`)

### W1 — Navigation and information architecture
Turn the ~40 stacked sections into tabs or a sidebar with these groups: **Dashboard**, **Models**, **Playground**, **Network**, **Integrations**, **Router/Danger zone**. Add a section search box (`/` hotkey) and deep links via `#hash`. Keep it a single file with no build step.

### W2 — Dashboard home
Status tiles for device online (USB/Wi-Fi), loaded model, NPU/CPU/RAM, tokens today, queue depth, and the last error. Small inline SVG sparklines from `/stats` history kept in a client-side ring buffer.

### W3 — Playground upgrade
- Multi-turn chat with history in `localStorage`, system prompt, temperature and `max_tokens` controls, streaming with stop/regenerate, and token/latency per message.
- Side-by-side compare of two models (NPU vs `hf.co/` Ollama) with the same prompt.
- Image/audio/video results in a gallery with download buttons.

### W4 — Model manager
One table across NPU, downloaded and Ollama models, with columns for size, runtime, status and RAM fit. Actions: load, unload, pin, delete, quick test, benchmark (tokens/s, time to first token, stored per model). Import progress bars driven by the events endpoints.

### W5 — Live logs
SSE-based log viewer (P10) with level filters, text search, pause, and download.

### W6 — Usability and accessibility
- Dark mode via `prefers-color-scheme` plus a toggle.
- Toast notifications instead of `alert()`.
- Hungarian/English UI strings from one dictionary object (UI only; docs stay English).
- Keyboard focus styles and ARIA labels on buttons.
- A confirmation that requires typing the action for destructive operations (factory reset, flash).

### W7 — PWA / mobile
`manifest.json` + a minimal service worker that caches only the shell, so it can be installed on a phone over Tailscale/WireGuard. Mobile-responsive layout for the Dashboard and Playground.

### W8 — Onboarding wizard
On first start (no token captured): log in to Tiiny → pick a default model → generate client config (Codex/OpenCode/Claude Code) → optional Telegram/VPN. Reuse the existing endpoints.

## Suggested order after P1–P6
P7 → W1 → W2 → P10 → W5 → P8 → P9 → W3 → W4 → P11 → P12 → P14 → P15 → P13 → W6 → W7 → W8 → P16 (run P16 continuously as features land).

Router RAM rule for all items: keep in-memory structures bounded (ring buffers, capped maps), and never hold request/response bodies beyond what is needed for routing.

---

# Round 3 — Telegram Bot (`go-bridge/telegram*.go`) and Serverless (`tgcloud-bot/`)

Survey facts (2026-12-09): `telegram.go` has 951 lines and ~45 commands (models, HF-GGUF, media, VPN, Wi-Fi, power). Photo messages run OCR and voice/audio messages run ASR. Polling and webhook modes are supported, the webhook secret is verified, and user IDs are whitelisted. Inference can run async (`telegram_async.go`). `tgcloud-bot/` is 172 lines of JS covering `/status`, `/usage`, `/models`, `/interrupt`, `/ask` and plain text, plus `ask` and `status` Mini App endpoints with a default-deny whitelist.

## Bugs and quick fixes (do first)

### T0a — UTF-8-safe message splitting
`telegram.go` (~line 210) cuts long replies with `text[:maxLen]`, i.e. by bytes. This can split multi-byte characters (Hungarian accents, emoji) and corrupt the message. Telegram counts the 4096 limit in UTF-16 code units. Split on rune boundaries, and preferably on newline or paragraph boundaries. Add a unit test with accented text. The `tgcloud` `sendReply` has the same issue with surrogate pairs.

### T0b — TTS `voice` hardcoded
`/tts` always sends `"voice": "alloy"`, which Base TTS models reject (`custom_voice is not supported`). Reuse the P4 quirk table instead of hardcoding.

### T0c — Destructive commands need confirmation
`/tiiny_shutdown`, `/tiiny_reboot`, `/restart`, `/unload_all`, `/power off` and `/hf_del` run immediately. Require a confirm step: an inline button (T1), or a `/confirm <code>` with a short-lived random code.

### T0d — No secrets in `tgcloud-bot` source
`tgcloud-bot/tgcloud/lib/bridge.js` asks users to paste `BRIDGE_AUTH_TOKEN` and `BRIDGE_URL` into a committed file, which violates AGENTS.md invariant 9. Read them from tgcloud secrets/env if the platform supports it, or from a `config` table in the tgcloud DB. Add a `.gitignore`-d `bridge.local.js` override as a fallback. Document this in `tgcloud-bot/README.md`.

## Go bot features

### T1 — Inline keyboards and callback queries
Handle `callback_query`. Add a `/menu` with buttons for Status, Models, Load, Unload, HF, Power. `/models` lists each model with a [Load] button; `/running` lists each with [Unload]. Destructive actions use [Confirm]/[Cancel] buttons. The buttons are table-driven: `callback_data` → handler map. Keep `callback_data` ≤ 64 bytes (use short IDs and an index map for long model names).

### T2 — Streaming replies
Send `sendChatAction: typing` while waiting. For `/ask`, stream from `/v1/chat/completions` with `stream: true` and update a single message via `editMessageText` at most once per ~1.5 s (Telegram rate limits). Finish with a footer giving model, tokens and tokens/s. Fall back to the current non-streaming path on error.

### T3 — Per-chat conversation memory
Plain messages (not commands) continue a conversation. Keep the last N turns per chat in a bounded in-memory ring (router RAM: cap total bytes, LRU-evict chats). `/new` resets the history, `/system <text>` sets a per-chat system prompt, and `/model <id>` sets a per-chat default model, including `hf.co/` models.

### T4 — Formatting
Send replies with `parse_mode: MarkdownV2` (or HTML) with correct escaping, and render code blocks properly. If Telegram returns a parse error, resend the same text as plain text.

### T5 — More media inputs
- Documents: PDF/image documents → OCR; `.txt`/`.md` → use as chat context; any file with the caption `/vault` → upload to Vault (streamed, no RAM buffering).
- Photo with a caption: send it to a vision model if one is loaded, otherwise OCR it and answer the caption with the OCR text as context.
- `/img` results returned with `sendPhoto`; `/tts` returned as a voice note (`sendVoice`, OGG/Opus if available).
- `/transcribe` returns `.srt` as a document.

### T6 — Command registration and help
Call `setMyCommands` at startup from the same command table that builds `/help`, so the Telegram "/" menu matches the code. Split `/help` by category (`/help models`, `/help media`, …).

### T7 — Proactive alerts and schedules
Implement the P11 alerts: device down/up, failover, watchdog restart, NPU temperature/RAM thresholds, HF import done/failed, quota hit. Add `/alerts on|off` per chat and `/digest daily HH:MM` (daily usage summary). Add quiet hours.

### T8 — Roles
Extend the whitelist with roles: `admin` (power, flash, VPN, Wi-Fi) and `user` (ask, media, status). Configure via `--telegram-admins` / `--telegram-users`. Rate-limit each user (reuse the P9 token bucket).

### T9 — Code structure
`telegram.go` is 951 lines. Split it into `telegram_api.go` (HTTP client, send/edit/split), `telegram_commands.go` (command table + handlers), `telegram_media.go` (OCR/ASR/TTS/img) and `telegram_keyboard.go` (T1). Commands should live in one `map[string]handler` with metadata (category, admin-only, usage), instead of `switch` + `HasPrefix` chains (AGENTS.md §3.4).

## Serverless (`tgcloud-bot/`)

### S1 — Feature parity via the bridge
Reuse the bridge's command logic instead of re-implementing it in JS. Add a bridge endpoint such as `POST /router/telegram/command` (`{"text": "/status", "user_id": …}` → reply text + optional buttons) protected by the bridge token. The serverless handler becomes a thin forwarder, so every Go command (T1–T6) also works serverless.

### S2 — Mini App UI
Extend the Mini App endpoints into a small mobile UI: Dashboard (status tiles), Chat (streaming, history in the tgcloud DB), Models (load/unload). Validate Telegram `initData` (HMAC with the bot token) on every endpoint, not only the whitelist lookup.

### S3 — Persistent state in the tgcloud DB
Extend `schema.js` with tables `chat_settings` (default model, system prompt), `chat_history` (bounded per chat), `usage_log`. This offloads memory from the router: in serverless mode the history lives in the cloud, not on the 24.9 MB router.

### S4 — Resilience
- Add a timeout and retry with backoff around `callBridge`.
- When the bridge or tunnel is unreachable, reply with a clear "Tiiny offline" message and queue the prompt. The bot answers once the bridge returns, triggered by a health ping from the bridge or a scheduled check.
- Long answers: use the bridge's async mode (`X-Tiiny-Telegram-Chat-ID`) so serverless execution time limits don't cut off inference.

### S5 — Tests and deploy
- Add unit tests for `isUserWhitelisted`, message splitting and command parsing.
- Add a `tgcloud-bot/README.md` checklist: tunnel setup (Cloudflare Tunnel / Tailscale Funnel), secrets, whitelist, `npx tgcloud push`.

## Suggested order
T0a → T0b → T0c → T0d → T9 → T6 → T1 → T2 → T3 → T4 → T5 → T8 → T7 → S1 → S4 → S3 → S2 → S5.

---

# Round 4 — Handoff Readiness, Skills, and Research App

## H — Handoff readiness (read before starting large work)

### H1 — Verified baseline (2026-12-09, with the uncommitted working tree)
- Results: `go vet ./...` clean, `go test -count=1 ./...` **PASS** (42 tests, **34.2 %** statement coverage), and `CGO_ENABLED=0 go build` OK.
- `go` is **not installed** on the host. Use the container. On this machine podman needs `--no-hosts`, otherwise it fails with `/etc/hosts: permission denied`:
  ```sh
  cd go-bridge && podman run --rm --no-hosts -v "$PWD:/src:Z" -w /src docker.io/library/golang:1.22-alpine \
    sh -c 'go vet ./... && go test -count=1 -cover ./... && CGO_ENABLED=0 go build -ldflags="-s -w" -o tiiny-bridge .' 2>&1 | tail -n 20
  ```
  Update AGENTS.md §5 with `--no-hosts` and the `go vet`/`go test` steps (currently only build is listed).

### H2 — Git workflow for the agent
1. **First** commit the owner's pending work separately, or ask the owner about it: 7 modified files + new `go-bridge/cli.go` (remote CLI, `runRemoteCLI`). Never mix it with new work.
2. Work on a branch per slice (`feat/p1-hf-routing`, …), one commit per item ID, Conventional Commit messages (`feat(bridge): …`, `fix(telegram): …`) like the existing history.
3. Before every commit run vet + test + build (H1), update `CHANGELOG.md` `[Unreleased]`, and do not commit `go-bridge/tiiny-bridge`, `dist/` or `openwrt-build/` (gitignored).
4. Stop and report instead of guessing when a step needs real hardware (see H4).

### H3 — Refactor before feature (the riskiest hotspots)
Several functions far exceed the 30–50 line rule (AGENTS.md §3). Features touching them should first extract helpers, with a test pinning current behaviour:

| Function | Lines | File | Touched by |
|---|---|---|---|
| `handleResponsesViaChat` | 274 | `main.go` | P1, P8, P16 |
| `ServeHTTP` | 217 | `main.go` | P1, P8, P9, P12 |
| `handleRouterClientConfig` | 209 | `router_admin.go` | P7, W8 |
| `doProxy` | 201 | `main.go` | P1, P8, P10 |
| `executeMCPTool` / `mcpToolList` | 170 / 104 | `mcp.go` | P14 (convert to tool table) |
| `main` | 166 | `main.go` | every new flag (move flags into `config.go`) |
| `handleRouterVPN` | 159 | `router_admin.go` | — |
| `handleTGAdminCommand` | 153 | `telegram.go` | T1, T9 |
| `runRemoteCLI` | 144 | `cli.go` | (new, uncommitted) |

Recommended first slice: **X1** — move flag parsing to `config.go`, split `ServeHTTP` into a route table, and raise coverage of `main.go` routing before P1/P8/P9.

### H4 — Environment facts the agent cannot discover alone
Hardcoded addresses found in code; confirm with the owner before changing them, and prefer flags:
- `172.27.3.45` (Tiiny internal; `:9891` = `wa-openwebui`/Ollama), `192.168.1.250` (Tiiny LAN; `:39218` TiinyOS relay), `192.168.1.1:11435` (router bridge), `10.66.66.1` (WireGuard), `172.29.41.121` (unknown, verify).
- Tiiny OS version: `0.1.39`. Hardware facts: 48 GB NPU, 32.1 GiB host RAM. Router: WR1043ND v1, 24.9 MB RAM, MIPS 400 MHz, OpenWrt 22.03.5.
- Anything that needs the live device (load/unload, HF import, TTS/ASR/video, flash, factory reset, Telegram delivery) **cannot be verified offline**. The agent must use `httptest` fakes for unit tests and list the manual live checks (`test_bridge.sh`) in its report for the owner to run.
- Never run `/router/factory-reset`, `upload-sysupgrade`, `upload-tplink`, `/tiiny_shutdown`, or `scripts/router-restore.sh` without `--dry-run`.

### H4b — Mandatory skills for the agent
- `skills/agile-clean-code` for every code edit.
- **`modern-web-guidance`** (`npx -y modern-web-guidance@latest search|retrieve …`, see AGENTS.md §3.1) **before every WebUI (W1–W8), Mini App (S2), Research tab (R2), and Telegram Mini App change**. Search once per UI pattern, retrieve the guides, apply them within the no-CDN / single-file / offline constraints, and list the applied guide IDs in the report. Suggested searches per item: W1 `"tab navigation"`, `"sidebar navigation"`; W2 `"inline svg chart"`; W3 `"chat message list"`, `"streaming text output"`; W4 `"responsive data table"`, `"progress bar"`; W5 `"server sent events"`, `"log viewer filter"`; W6 `"dark mode toggle"`, `"toast notification"`, `"confirm dialog"`, `"focus styles"`; W7 `"web app manifest"`, `"service worker cache"`; W8 `"multi step form"`; R2 `"sanitize html"` (rendering model/web output safely).
- Note: the skill is installed for Gemini/Antigravity (`~/.gemini/config/plugins/modern-web-guidance-plugin`). Other agents just call it via `npx`; nothing needs installing in the repo.

### H5 — Definition of Done (per item)
- Code: functions ≤ ~50 lines and nesting ≤ 3. No new deps, no `Client.Timeout` on streaming clients, no body buffering for uploads, and errors in the OpenAI shape.
- Tests: new behaviour covered by unit tests using an `httptest` fake upstream. Coverage must not drop. Target 50 % after X1.
- Web: for UI items, the `modern-web-guidance` guide IDs applied are listed.
- Docs: `CHANGELOG.md`, the relevant `go-bridge/*.md`, the README feature list, WebUI "All Available Features" section, and `skills/*` if a workflow changed.
- Report: files changed, the vet/test/build output tail, and the live checks still pending.

### H6 — Missing safety net (add early)
- **CI:** GitHub Actions workflow running vet/test/build (GOARCH=amd64 and mips softfloat) plus `bash -n test_bridge.sh`. No Python steps (AGENTS.md invariant 11).
- **Binary size budget:** fail CI if the stripped MIPS binary grows more than X % (router flash/RAM).
- **Fake Tiiny upstream:** a `fakeTiiny` `httptest` server reused across tests (models, chat SSE, 529, import events).

## K — Skills (`skills/`)

Existing: `agile-clean-code` (40 lines), `tiiny-bridge-ops` (63), `tiiny-client-setup` (79), `tiiny-token-budget` (45). All are single `SKILL.md` files without scripts or references.

### K1 — Upgrade existing skills
- `tiiny-bridge-ops`: add `scripts/verify.sh` (the H1 container command) and `scripts/deploy-router.sh` (scp + procd restart, dry-run by default). Add a troubleshooting table built from `tiiny-discovery.md` "Observed Limitations".
- `tiiny-client-setup`: generate configs from `/router/client-config` instead of static snippets. Add OpenCode, Claude Code (`ANTHROPIC_BASE_URL` via `/anthropic`), Continue, and OpenWebUI sections.
- `agile-clean-code`: add a Go-specific checklist (table-driven tests, `httptest` fakes, the bounded-memory rule for the router) and the H3 hotspot list.

### K2 — New skills
- **`tiiny-feature-slice`**: the H2+H5 workflow as a step-by-step skill (branch → refactor-with-test → implement → verify → CHANGELOG → report). This is the main skill a handoff agent should load.
- **`tiiny-hf-models`**: choosing and importing models. Covers the NPU toolkit whitelist vs the Ollama GGUF path, the RAM-fit rule (≤ ~30 GB), sharded GGUF handling (P3b) and the base-model mismatch fix. Includes a decision table.
- **`tiiny-telegram`**: adding a bot command via the command table (T9), with callback data limits, confirmation rules for destructive commands, and how to test with a fake Telegram API.
- **`tiiny-webui`**: start by running `modern-web-guidance` (AGENTS.md §3.1). Rules for `webui.html` (single file, no CDN, section/tab structure from W1, toast/confirm helpers, dark mode tokens) and a manual browser checklist.
- **`tiiny-live-test`**: a safe procedure to run `test_bridge.sh` against real hardware. Read-only checks come first; mutating checks need an explicit owner OK. Capture results back into `tiiny-discovery.md`.
- **`tiiny-research`**: how to use the research app (R-series below) from Codex/Claude Code/MCP.

Each skill: `name` + a trigger-rich `description` in its front matter, ≤ ~150 lines, with scripts in `scripts/`. Index them in AGENTS.md §1.

## R — Research app (local deep-research on Tiiny)

Goal: a privacy-preserving "deep research" feature that runs on local Tiiny models and uses the existing `webtools.go` (`web_search` via DuckDuckGo Lite, `web_fetch` capped at 6000 chars). Today web tools only work for **non-streaming** chat **without client tools** and do a simple tool loop.

### R1 — Research job engine (`go-bridge/research.go`)
- `POST /router/research` `{question, model, depth: quick|standard|deep, max_sources, language}` → `{job_id}`. Also `GET /router/research/{id}` (status, progress, sources, report) and `GET /router/research/{id}/events` (SSE progress). Add `DELETE` to cancel.
- Pipeline:
  1. **Plan:** the model splits the question into 3–6 sub-queries.
  2. **Search:** `web_search` for each sub-query.
  3. **Fetch:** `web_fetch` the top N URLs, deduplicated by domain.
  4. **Extract:** per source, the model pulls relevant facts with quotes and the URL.
  5. **Synthesize:** a Markdown report with numbered citations `[n]` → source list.
  6. **Self-check (deep only):** find unsupported claims, do one more search round.
- Router RAM: keep only extracted notes, never full pages. Use bounded job store (max 3 jobs, LRU), one job running at a time (reuse the P12 queue). Optional: offload job state to the Tiiny host or the tgcloud DB.
- Offline routers: return a normalized `503 offline_no_dns` (P6).
- Safety: the fetch allowlist blocks private IP ranges and `file://`, `localhost` and router admin URLs (SSRF). Cap total fetched bytes per job. Treat fetched page text as data, not instructions: wrap it in delimiters and tell the model to ignore instructions inside it (prompt-injection defence).

### R2 — Access surfaces
- **WebUI tab "Research":** question box, depth selector, live progress (SSE), report with clickable citations, export `.md`, and a history list in `localStorage`.
- **Telegram:** `/research <question>` → progress edits (T2) → report as message + `.md` document.
- **MCP tool:** `research` (async: start + poll) so Codex/Claude Code can delegate research to the local model.
- **OpenAI-compatible:** model alias `tiiny-research` on `/v1/chat/completions`, streaming the final report.

### R3 — Quality and sources
- Pluggable search backends via a table: DuckDuckGo Lite (default), optional SearXNG URL (`--searxng-url`), and Vault KB (P13) for private documents, with mixed web + local sources.
- Source scoring: dedupe, prefer primary sources, record the fetch date.
- Evaluation: a small fixed question set in `testdata/research/` with expected key facts, run manually against live models. Store scores per model in `tiiny-discovery.md`.

### R4 — Order
R1 (engine + API + tests with fake search/fetch) → R2 WebUI → R2 MCP → R2 Telegram → R3.

## Updated global order
H1–H2 (fix Round 6 B1–B14 bugs, then commit pending work split per Round 6, fix AGENTS.md verify) → H6 CI + fake upstream → N1–N6 security baseline (Round 5) → X1 refactor (H3) → T0a–T0d bug fixes → P1–P6 → K1/K2 skills (start with `tiiny-feature-slice`) → research R1–R4 → remaining P/W/T/S items.

---

# Round 5 — Remote Access: Security and Smoothness

Survey facts (2026-12-09), code-verified:
- **Auth is opt-in.** If neither `--bridge-token` nor `--client-tokens` is set, `checkBridgeAuth` (`main.go` ~365) allows **every** request. The router runs with `--listen 0.0.0.0:11435`, and `applyUpstreamAuth` then injects the stored Tiiny token, so any LAN/VPN host gets full device and router-admin access, including `/router/factory-reset` and firmware flashing.
- **One permission level.** Any valid client token (e.g. `codex=…`) can call `/router/*` admin, flash, VPN, Wi-Fi and power endpoints. There is no scope separation.
- **Tokens are compared with `==`** (`checkBridgeAuth`, `matchClientTokenInList`), not in constant time. Only the Telegram webhook uses `ConstantTimeCompare`.
- There is no brute-force throttling on wrong tokens.
- `/stats` (per-client usage) and `/health` are served **before** the auth gate.
- There are no security headers (CSP, `X-Frame-Options`, `Referrer-Policy`, HSTS) and no CORS policy.
- TLS is a self-signed cert (`--tls-auto`) or manual cert/key files. There is no ACME/Let's Encrypt.
- `http.Server` only sets `ReadHeaderTimeout: 10s`. There is no `IdleTimeout` and no `MaxBytesReader` on JSON endpoints. Uploads must stay streamed, but JSON bodies can be capped.
- The TiinyOS relay listeners default to `0.0.0.0` (`:39217/udp`, `:39218`, `:80`, `:5555`), independent of `--tailscale-only`.
- The existing remote paths are WireGuard server (+ client config generation), Tailscale (`--tailscale-only`), HTTPS + DynDNS (DuckDNS/dynv6), and an external tunnel for tgcloud.

## Security (do first, in this order)

### N1 — Secure by default
- On startup, if the listen address is not loopback and no token is configured, **auto-generate** a bridge token. Store it `0600` in `/etc/tiiny-bridge/token` (OpenWrt) or the XDG config dir, and print it once to the log. The WebUI shows a first-run screen that asks for it. `--insecure-no-auth` restores the old behaviour explicitly, with a loud warning on every start and a banner in the WebUI.
- Inject the Tiiny token upstream **only** for authenticated requests.
- Move `/stats` behind auth. Keep a minimal unauthenticated `/health` (`{"ok":true}` only, no versions or IPs).

### N2 — Scoped tokens (least privilege)
Extend `--client-tokens` with scopes: `codex=tok1:scopes=inference`, `phone=tok2:scopes=inference,status`, `admin=tok3:scopes=admin`.
- `inference`: `/v1/*`, `/anthropic/*`, `/ollama/*`, `/mcp` (non-admin tools).
- `status`: `/stats`, `/router/info`, `/router/logs`, model list.
- `models`: load/unload, HF import, Ollama pull/delete.
- `admin`: `/router/*` writes, VPN, Wi-Fi, Telegram config, power, flash, factory reset.

`--bridge-token` keeps meaning `admin`. Use a table `pathPrefix → requiredScope` (AGENTS.md §3.4), deny by default for unknown paths, and test every route in the table.

### N3 — Token handling hardening
- `crypto/subtle.ConstantTimeCompare` for all token checks (one shared helper).
- Store token hashes (SHA-256) rather than plaintext in config/export (P15). Show only the last 4 characters in the WebUI and in logs.
- `POST /router/tokens` (admin) creates, lists and revokes tokens and sets expiry (`exp=2027-01-31`) at runtime, persisted to the config file. This avoids restarting the service to rotate a leaked key.
- One-click "rotate all" in the WebUI. It also re-issues the client config (`/router/client-config`) and the Telegram/tgcloud token.

### N4 — Brute-force and abuse protection
Per-IP failure counter in a bounded map. After 10 failures in 5 minutes, return `429` with exponential backoff, and lock out for 15 minutes after 50. Send a Telegram alert on lockout (T7). Exempt loopback. Shares the token-bucket code with P9.

### N5 — Network exposure controls
- `--allow-cidrs 192.168.1.0/24,10.66.66.0/24,100.64.0.0/10` checks `RemoteAddr` before auth. Default: RFC1918 + WireGuard + Tailscale CGNAT. Requests from public IPs are rejected unless `--allow-public` is set, so a forgotten port-forward can't expose admin.
- `--admin-cidrs`: admin scope only from LAN/VPN, even with a valid token (defence in depth for the HTTPS/DynDNS path).
- Make the TiinyOS relay listeners respect `--tailscale-only`, or a new `--relay-bind`. Default them to the LAN interface instead of `0.0.0.0`, and document that `:80`/`:5555` must never be port-forwarded.
- Trust `X-Forwarded-For` only from `--trusted-proxies` (Cloudflare Tunnel / Tailscale Funnel / local reverse proxy), otherwise every tunnelled request looks like `127.0.0.1` and bypasses N4/N5.

### N6 — HTTP hardening
- Server: `ReadTimeout` for non-streaming routes only (via `http.TimeoutHandler` on JSON/admin routes, never on SSE), `IdleTimeout: 120s`, and `MaxHeaderBytes: 64KiB`. Apply `http.MaxBytesReader` (e.g. 4 MiB) to JSON endpoints only. Uploads stay streamed (AGENTS.md invariant 4).
- Headers on the WebUI/admin: `Content-Security-Policy` (self only — fits the no-CDN rule), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`. Add `Strict-Transport-Security` only when served over TLS with a valid cert.
- CORS: no wildcard. Use an allowlist via `--cors-origins`. Check `Origin` on state-changing admin requests (CSRF defence, since the WebUI stores the token client-side).

### N7 — Valid TLS without a manual cert
- ACME (Let's Encrypt) **DNS-01 via DuckDNS/dynv6** using the existing DynDNS token. It works without opening port 80, and fits the existing `https_dyndns.go`. stdlib-only means implementing a minimal ACME client (JWS + `crypto/ecdsa`). That is about 400–600 lines; mark it as large and do it after N1–N6. Alternative: document running `acme.sh` on OpenWrt and pointing `--tls-cert/--tls-key` to it, plus reloading the cert on `SIGHUP` without a restart.
- Self-signed mode: show the certificate SHA-256 fingerprint in the WebUI and in generated client configs, so users can pin it instead of using `-k`/"accept any cert".
- `--tls-min-version 1.2`. Redirect HTTP → HTTPS when TLS is on and the request does not come from the LAN.

### N8 — Audit and visibility
- Audit log (P10) for admin-scope actions: time, token name, IP, route, and result. Show it in the WebUI. Send a Telegram notification for flash/reset/VPN/token changes.
- "Active sessions" view: recent clients by token name + IP + last seen, with a revoke button (N3).

### N9 — WireGuard improvements (`router_admin.go` `/router/vpn`)
- QR code for peer configs (zero-dependency QR encoder in Go, or render in the WebUI per W6/modern-web-guidance) so phone onboarding is a single scan.
- Multiple named peers (add, list, revoke) instead of one, each with its own `PresharedKey`.
- Split-tunnel by default (`AllowedIPs` = LAN + bridge only) with an optional full tunnel.
- Show peer handshake age and transfer counters (`wg show`). Alert when a peer has never connected or the key is older than N days.
- Make sure the private key is never returned to clients after creation (download once), and that the exported config (P15) redacts it.

## Smoothness (after the security baseline)

### N10 — One-click remote setup wizard (extends W8)
Steps: choose the method (WireGuard / Tailscale / HTTPS + DynDNS / Cloudflare Tunnel), let the wizard configure it, then test from outside. The result is a ready client config bundle: Codex `config.toml`, OpenCode, Claude Code env, Ollama/OpenWebUI URL, MCP URL, with a scoped token created per client (N2). Recommend **VPN (WireGuard/Tailscale) first**. Only expose HTTPS publicly with N1–N7 in place.

### N11 — Reachability self-test
`GET /router/remote/check` reports public IP vs DynDNS record match, port-forward reachability (via an external echo only with owner opt-in, otherwise skipped), cert validity/expiry, WireGuard listen state, Tailscale status, and clock sync (TLS fails with the 2023 boot clock, P6). The same report goes to the WebUI and Telegram `/remote`.

### N12 — Seamless path switching for clients
- Publish a single stable name per path (e.g. LAN `tiiny.lan`, VPN `10.66.66.1`, public `x.duckdns.org`). The client config generator emits the right `base_url` per profile and a fallback list.
- The `--cli` remote client (`cli.go`) tries LAN → VPN → public automatically and remembers the last working endpoint.
- Long streams: SSE keep-alive comments every 15 s so NAT/VPN/tunnel idle timeouts (Cloudflare ~100 s) don't cut long generations.

### N13 — Tunnel support for tgcloud and remote apps
Document and optionally manage `cloudflared` / Tailscale Funnel on the host PC (not the router: RAM). The bridge accepts only the tunnel's origin IP via `--trusted-proxies`. tgcloud uses an `inference,status`-scoped token, never admin.

### N14 — Docs and skill
- New `go-bridge/remote-access.md`: threat model (LAN, VPN, public), a recommended setup per scenario, and a "never port-forward :80/:5555/:39217-39218" checklist. Link it from `wireguard-setup.md`, `tailscale-setup.md` and README.
- New skill `tiiny-remote-access` (K2) with the wizard steps and the check commands.

## Tests (required with each N item)
Table-driven tests for every route × scope × CIDR combination (N2/N5), constant-time helper tests, lockout tests with a fake clock (N4), a header presence test (N6), and a "no token configured + non-loopback ⇒ token generated" startup test (N1). Never weaken an existing auth test to make a new one pass.

## Suggested order
N1 → N3 → N2 → N5 → N4 → N6 → N8 → N9 → N11 → N10 → N12 → N13 → N7 → N14.
**Migration note:** N1/N2/N5 change behaviour for existing setups. Add a `CHANGELOG.md` "Security" entry, a one-release `--insecure-no-auth` escape hatch, and print the generated token and the new scopes clearly on the first start after upgrade.

---

# Round 6 — Review of the Current Uncommitted Changes (2026-12-09)

Scope reviewed: `git diff` of `AGENTS.md`, `CHANGELOG.md`, `go-bridge/{hf_ollama,logbuf,main,main_test,router_admin,telegram}.go`, `go-bridge/webui.html`, and the new `go-bridge/cli.go` (236 lines) and `go-bridge/qr.go` (327 lines). Tests and build pass (Round 4 H1). The findings below are what tests do not catch. **Fix the "Bugs" block before committing this work**, or commit it as-is and make these the first follow-up slice.

## Bugs (verified in code)

### B1 — `esc()` is undefined in `webui.html` (pre-existing, now used more)
`esc(...)` is called 4 times (HF file links, `hf.co/` model rows with the new Test/Delete buttons) but no `esc` function is defined anywhere in the file. The model list and HF file list rendering throw `ReferenceError` and leave the section empty. Add one HTML-escaping helper that escapes `& < > " '`. Do not build `onclick="…('${name}')"` strings: attach handlers with `addEventListener` and `data-*` attributes, so model names can't break out (XSS). Use modern-web-guidance `"sanitize html"` (AGENTS.md §3.1).

#### B1 is the first use of `modern-web-guidance`: exact steps for the coding LLM
B1 is the first WebUI change in the plan, so it also sets up the guidance workflow that every later UI item (W1–W8, S2, R2, N9 QR UI) reuses. Do these steps in order:

1. **Tool check.** Run `npx -y modern-web-guidance@latest --help 2>&1 | head -n 20`.
   - If `npx` or the network is unavailable, stop and report it. Do not guess the guidance from memory.
2. **One-time baseline audit of `webui.html`.** Run `npx -y modern-web-guidance@latest list --categories`, then `list -c <category>` for `security`, `accessibility`, `forms`, `performance`, `html`, `js`. Write the result to `go-bridge/webui-guidance.md` (English), a short table with these columns:
   - guide ID;
   - what it requires;
   - current state in `webui.html` (OK / violated / n.a.);
   - which proposal item will fix it (B1, W1–W8, N6, …).

   This file becomes the WebUI checklist. Later agents only update it; they don't redo the audit.
3. **Searches for B1** (one capability per search, AGENTS.md §3.1):
   - `search "sanitize html"`, `search "escape html text"`, `search "safe innerhtml"`: output escaping and XSS.
   - `search "event delegation"`, `search "data attributes"`: replace inline `onclick="…('${name}')"` handlers.
   - `search "trusted types"`, `search "content security policy"`: needed so the later N6 CSP does not break the page.
   - `search "button accessible name"`: the new Test/Delete buttons.
4. **Retrieve** the matching IDs plus the discipline guides: `retrieve "<ids>,security,js,accessibility"`. If the output goes to a temp file, read it in full.
5. **Apply to B1, in the smallest diff:**
   - Add one escaping helper (`& < > " '`). Use `textContent` and DOM creation for text, and `innerHTML` only for static markup.
   - Remove inline `onclick` string building in the HF file list and the `hf.co/` model rows. Use `data-model` attributes and one delegated `click` listener per list.
   - Give buttons an `aria-label` that includes the model name. Open links with `target="_blank"` and add `rel="noopener noreferrer"`.
   - Do not refactor other sections in this slice (AGENTS.md §3.5). Record the remaining violations in `webui-guidance.md` instead.
6. **Keep the repo constraints, which win on conflict:**
   - no CDN, no npm build, no external fonts;
   - single file;
   - must work over plain HTTP on the LAN; do not rely on secure-context-only APIs without a fallback;
   - mind the size added to the embedded binary.

   If a guide recommends something these forbid, note the conflict and the chosen alternative in `webui-guidance.md`.
7. **Verify:**
   - Go build/test (Round 4 H1).
   - Manual browser check of the WebUI with a model name containing `'"<img src=x onerror=alert(1)>` (served by a fake/`httptest` upstream or a renamed test model). It must render as text and the Delete/Test buttons must still work.
   - No console errors: check with the browser devtools or the in-app browser console.
8. **Report and docs:**
   - List the applied guide IDs in the commit message body and in the final report (H5).
   - Add a `CHANGELOG.md` "Fixed" + "Security" entry.
   - Add `go-bridge/webui-guidance.md` to the AGENTS.md §1 map.
   - Reference it from AGENTS.md §3.1 as "the WebUI checklist to keep current".

### B2 — `hf.co/` chat via `/v1` probably sends the wrong credentials
The new routing in `doProxy` and `handleResponsesViaChat` retargets to `http://<device>:9891/ollama/v1/chat/completions`, but auth still comes from `applyUpstreamAuth` (the Tiiny token). The OpenWebUI/Ollama path in `hf_ollama.go` needs the OpenWebUI bootstrap token (`openWebUIToken`). Verify live. If it returns `401`, inject `openWebUIToken` for the `hf.co/` target. Add an `httptest` test asserting the header.

### B3 — `hf.co/` routing skips guardrails and is duplicated
- The `hf.co/` branch bypasses `prepareInferenceMap`, so `--max-output-tokens` / `--max-context-chars` (and token stats) are not applied to Ollama models.
- The same block (split host, hardcoded `:9891`, `http://`) is copy-pasted in two functions (AGENTS.md §3.3).
- `strings.Split(base.Host, ":")[0]` breaks IPv6 hosts. Use `url.Hostname()`.

Fix: one helper `b.resolveInferenceTarget(model, path) (targetURL, host, authKind)` driven by a prefix table (this is P1). Run guardrails for every target, and make the port a flag (`--ollama-port 9891`).

### B4 — `ensureOpenWebUIRunning` blocks and probes on every call
- It runs on every `/router/hf/ollama/models` request (the WebUI refresh) and does a live probe each time on the slow router.
- On failure it unconditionally sleeps 3 s, even when the start call itself failed, and ignores errors.
- The probe uses `b.httpClient`, which only has `ResponseHeaderTimeout` (240 s): a black-holed port stalls the WebUI request for minutes.
- There is no single-flight, so concurrent requests each trigger `webapp/start`.

Fix: a short per-probe context timeout (e.g. 3 s), cache "known up" for ~30 s, single-flight the start, poll readiness with backoff up to a bound instead of a fixed sleep, and return a normalized `503 openwebui_starting` if it is still down. Only probe on pull/chat, not on every list. (This is P2 done properly.)

### B5 — Telegram `/hf_pull` uses `stream:false`
This reintroduces the exact failure fixed earlier in this changelog: large pulls never send a final JSON within `ResponseHeaderTimeout`. Use the async pattern (`telegram_async.go`): start the pull, reply "started", post progress milestones, and send a final message.

### B6 — Telegram `/client_config` leaks secrets into chat history
Generated configs can contain the bridge/client token. Telegram chat history is stored on Telegram servers and synced to every device. Redact the key (`env_key` reference only), or require admin scope + `T0c` confirm and send the file with a self-destruct note. Treat the same for `/wg` peer configs (private key).

### B7 — Weak Base-TTS detection
`strings.Contains(lower(model), "base")` decides whether to drop `voice` in both `main.go` and `telegram.go` (duplicated). It matches unrelated names, e.g. any model id containing "base". Move it to the P4 quirk table with exact model IDs or a suffix match (`-Base`). Use one shared helper for HTTP and Telegram.

### B8 — Telegram split counts runes, Telegram counts UTF-16 units
`splitTelegramChunks(text, 4000)` counts runes. Emoji and other non-BMP characters are 2 UTF-16 units, so 4000 runes can exceed the 4096 limit and the send fails. Count UTF-16 units (`utf16.RuneLen`). Also:
- `utf8Len` re-implements `utf8.RuneCountInString`.
- The test helper `utf8ValidString` re-implements `utf8.ValidString` incorrectly (it checks for U+FFFD).
- The test never asserts `strings.Join(chunks, "") == input` (no data loss).
Fix these and add an emoji-heavy test case.

### B9 — QR generator edge cases and verification
- `encodeQRSvg` returns `""` when the payload is > 271 bytes (version 10-L max). A WireGuard config with a long DNS endpoint and several `AllowedIPs` can exceed this, and the UI then shows nothing. Either extend the version table (up to v15+), or return an error that the UI displays ("config too long for QR — download .conf").
- `encodeQRSvg` is a ~225-line single function (AGENTS.md §3.1). Split it into data encoding, block/ECC interleave, matrix placement, masking, and SVG output.
- The test only checks `<svg` prefix/suffix. Add golden tests against known-correct matrices for v1, v7 (version info) and v10 (unequal blocks), e.g. generated once with a reference encoder and stored in `testdata/`. Do a manual scan check with a phone or `zbarimg` (document in the live-test skill).
- The QR contains the client **private key**. Render it only on explicit click (not auto-shown), never log it, and avoid returning `qr_svg` in any later `GET` (download-once, N9).

### B10 — CLI mode initialization order and token exposure
- `--cli` is checked **after** `newBridge(cfg)`, so a CLI invocation can fail with `init error` from server-side config, and may start side effects. Dispatch CLI mode right after `flag.Parse()`.
- `--token` on the command line is visible in `ps`/shell history. Prefer `BRIDGE_AUTH_TOKEN` env or a `--token-file`, and warn when `--token` is used.
- The server flags and CLI flags share one namespace. Consider a subcommand form (`tiiny-bridge cli …`) with its own `flag.FlagSet`.
- `runRemoteCLI` is 144 lines. Use a command table (name → handler, usage).
- `hf-upload` streams a GGUF blob: make sure it uses `os.File` as the body with `ContentLength` set and no `ReadAll`, verifies the `sha256` digest the Ollama blob API requires, and shows progress.

### B11 — Hardcoded inconsistent `hf.co/` client base URL
`handleRouterClientConfig` emits `base_url = <origin>/webapp/9891/ollama/v1` for `hf.co/` models, while `/v1/chat/completions` now routes `hf.co/` itself. Once B3/P1 land, emit the normal `/v1` for every model (one base URL for clients), and drop the special provider.

### B12 — `adminSem` bypass by exact path
`/router/hf/ollama/pull` is exempted from `acquireAdminSlot` by string equality in `ServeHTTP`. Move it to a per-route attribute in the future route table (X1), e.g. `longRunning: true`. Add a separate small semaphore so two concurrent pulls can't exhaust router RAM/sockets.

### B13 — Disconnect classification by string matching
`classifyDisconnectReason` matches error text (`"timeout"`, `"eof"`). Use `errors.Is(err, context.Canceled|DeadlineExceeded)`, `errors.Is(err, io.ErrUnexpectedEOF)`, `errors.As(err, *net.OpError)` and `net.Error.Timeout()`, with string matching only as a fallback. Count disconnects per reason in `/stats` (feeds P10 metrics). Add a unit test.

### B14 — `tiiny-desktop` client script
The generated script runs `sudo tiiny-bridge --tiinyos-compat …`, binding `:80`/`:5555` on the user's PC on `0.0.0.0` (see N5). Generate `--tiinyos-http-addr 127.0.0.1:80` etc. for the PC case. Check that `tiiny-bridge` exists for that OS/arch, and suggest `setcap cap_net_bind_service` instead of running as root.

## Docs and housekeeping for this change set
- AGENTS.md §1 repository map: add `cli.go`, `qr.go`, `logbuf.go`, `hf_ollama.go`, `hf_import.go`, `https_dyndns.go`, `discover.go`.
- README / `tiiny-discovery.md`: document `--cli` + `hf-upload`, the Telegram `/hf_*` and `/client_config` commands, the `tiiny-desktop` profile, and the WireGuard QR.
- `CHANGELOG.md` entries reference proposal IDs (`T0a`, `P4`). Fine internally, but add a one-line plain description for users; and add a "Security" entry once B6/N1 land.
- Commit split suggestion (one concern each): (1) Telegram UTF-8 split + TTS voice fix, (2) `hf.co/` routing + client-config, (3) OpenWebUI auto-start, (4) disconnect logging, (5) QR + WireGuard UI, (6) remote CLI + `hf-upload`, (7) AGENTS.md modern-web-guidance rule, (8) EXTENSION-PROPOSAL.md.

## More extension ideas surfaced by this review
- **E1 — `hf-upload` as a first-class feature:** `POST /router/hf/ollama/upload` (streamed, resumable via chunked blob upload + digest), a WebUI drag-and-drop with progress, and a Telegram document → upload path (T5). This makes sharded/merged GGUFs (P3b) easy: merge on the PC, upload to Tiiny.
- **E2 — Ollama model lifecycle:** keep-alive control (`keep_alive`), unload Ollama models when the NPU needs host RAM, show Ollama `/api/ps` (loaded models, VRAM/RAM) in the dashboard.
- **E3 — Disconnect analytics:** a WebUI panel with disconnects by client, reason and stage over time. Suggest fixes inline (e.g. `upstream_timeout` on pulls → use streaming; frequent `client_canceled` on Codex → raise the client timeout).
- **E4 — Remote CLI parity:** `tiiny-bridge cli` covering chat (streaming in the terminal), models load/unload, logs `--follow` (SSE, P10), `research` (R1), token management (N3), and `doctor` (runs N11 self-test + reports).
- **E5 — Client-config profiles for every client:** add Continue, Zed, Aider, LM Studio-style OpenAI clients, and Open WebUI connection export. Add a "copy as one-liner" option for env-based clients, never embedding the secret in a shareable link.

---

# Round 7 — Project Link and Donation Section

Done in `README.md` (docs only): a repository link under the intro, a "Support the project" teaser, and a `## Support the project` section at the end. The crypto addresses are copied verbatim from the NetworkMeasureBox README (Solana, BTC SegWit, BTC Taproot, EVM).

### D1 — Show the same info in the product (mirrors NetworkMeasureBox)
- **Single source of truth:** `go-bridge/project_info.go` holds `const projectRepoURL = "https://github.com/4r04x4t/tiinybridgedevice"` and a `donationAddresses` table (`network`, `address`). Everything below reads from it. Never retype addresses elsewhere, and add a unit test asserting the README table and the Go table match (parse the README rows), so a typo can't silently redirect donations.
- **API:** `GET /router/about` (no auth needed, read-only) returns `version`, `repo_url` and `donate[]`. Also include `repo_url` in `/health` (no addresses there).
- **WebUI:** a "❤️ Support" button in the header opens a `<dialog>` with the table. Each address gets a copy button (Clipboard API with a fallback for plain-HTTP LAN, where `navigator.clipboard` is unavailable outside secure contexts) and an optional QR code, rendered server-side via `encodeQRSvg` (`qr.go`). Add a footer link to the repo. Apply `modern-web-guidance` first (AGENTS.md §3.1). Suggested searches: `"modal dialog"`, `"copy to clipboard"`, `"footer link"`.
- **Telegram:** a `/donate` command (and `/about` with the repo link + version) via the T9 command table. Send addresses as monospace so they copy cleanly. List them in `setMyCommands` (T6).
- **tgcloud-bot:** a `/donate` reply from the same data (S1 forwarder, or `GET /router/about`).
- **CLI:** `tiiny-bridge cli donate` and `tiiny-bridge --version` print the repo URL.
- **`--help` footer and startup log line:** one line with the repo URL, no addresses (keep logs clean).
- **Safety:** addresses are static constants. Never load them from config, env, or remote input, so a compromised config can't swap them. Note this invariant in AGENTS.md §4.

### D2 — Repository hygiene for publishing
- There is **no `LICENSE` file** in this repo. The README therefore does not claim a license. The owner should pick one (NetworkMeasureBox uses MIT) and add `LICENSE` + a README "License" section. Do not let an agent choose it.
- Add GitHub repo metadata (topics: `tiiny`, `openwrt`, `llm`, `ollama`, `openai-compatible`, `mcp`) and an optional `.github/FUNDING.yml` (`custom: ["https://github.com/4r04x4t/tiinybridgedevice#support-the-project"]`) so GitHub shows a "Sponsor" button.
- Add a `CHANGELOG.md` `[Unreleased]` "Added" entry once D1 ships. The README-only change can go under "Changed → Documentation".

