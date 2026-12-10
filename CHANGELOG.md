# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

See [docs/UPGRADING.md](docs/UPGRADING.md) for the behaviour changes to check before upgrading a running bridge.

### Added
- **Agents and MCP:** Agent runs report `tools_unavailable` (tool and reason) when the egress or privilege rule took tools away, in the trace, the chat and Anthropic-format replies, the A2A reply and the job record.
- **Agents and MCP:** `"client"` on the admin job routes names the client that may poll the job with `job_status` / `job_result`.
- **Agents and MCP:** MCP `resources/read` and `prompts/get` for the listed agent entries (admin token over HTTP).
- **Development:** `VERIFY_RACE=1 sh scripts/verify.sh` also runs the Go race detector.
- **Routing:** Every client has a route mode, `local` (the default), `cloud` or `auto`, set through `GET`/`POST /router/route`, the CLI `route` command, the MCP `route_set` tool and the Telegram `/route` command. A mode can carry a duration and reverts to `local` when it ends; modes and aliases survive a restart.
- **Routing:** In `cloud` mode the inference paths (`/v1/chat/completions`, `/v1/responses`, `/v1/completions`, `/v1/embeddings`, `/v1/models`, `/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/anthropic/v1/models`) are streamed to the configured cloud upstream (`--cloud-openai-upstream`, `--cloud-anthropic-upstream`) with the bridge's own keys (`CLOUD_OPENAI_API_KEY`, `CLOUD_ANTHROPIC_API_KEY`). The client token needs the `cloud=true` scope, and `TIINY_CLOUD_DAILY_TOKEN_BUDGET` limits the cloud tokens used per UTC day.
- **Routing:** Per-client model aliases (`GET`/`POST /router/route/aliases`): an exact alias wins, then the longest matching prefix alias.
- **Routing:** The CLI command `use <local|cloud|auto> --tools <name,...> [--for <duration>]` switches several clients at once, prints the previous and the new mode and the commands that undo the change.
- **Routing:** A request with `X-EGRESS: local`, or from a client in `local` mode, never leaves the bridge and gets no web tools.
- **Routing:** `X-Tiiny-Served-By` names what answered a request: `local:<model>` or `cloud:<provider>`.
- **Routing:** The model name `tiiny-auto` lets the bridge choose: the vision model (`--vision-model` / `TIINY_VISION_MODEL`, else the default model) for requests with images, the helper model for short prompts without tools or `response_format`, and the default model otherwise. In `auto` route mode a helper choice that has not passed the `coding-agent` test suite is replaced by the default model (`X-Tiiny-Quality-Guard`).
- **Routing:** `--helper-model` / `TIINY_HELPER_MODEL` answers requests that send `X-Tiiny-Helper: true` or the model name `helper` or `fast`.
- **Routing:** `--fallback-chain` / `TIINY_FALLBACK_CHAIN` (`model-a>model-b`): after exhausted `529` retries, an unloading reply or an out-of-memory error the request is retried once on the next model, before any response bytes are sent.
- **Routing:** `--compute-plan` / `TIINY_COMPUTE_PLAN` names a CPU (Ollama) model next to the NPU model: a request with `X-Tiiny-Compute: cpu` or the model name `cpu` goes to it, and `tiiny-auto` uses it for short prompts when no helper model is set.
- **Routing:** Requests are routed by the first label of the `Host:` header as well as by path (`openai.*`, `anthropic.*`, `ollama.*`, `auth.*`, `wifi.*`, `vault.*` / `kb.*`, `connector.*`, `agents.*`, `p8800.*`).
- **Routing:** `--lan-passthrough` / `BRIDGE_LAN_PASSTHROUGH` relays requests to the device unchanged; `--offline` / `BRIDGE_OFFLINE` switches off Telegram polling and the web tools; `--local-domain` / `BRIDGE_LOCAL_DOMAIN` sets the local name reported on `/health`.
- **Models:** A request for a model that is installed but not running starts it first, unloading the running models when the device needs the memory. This covers chat, Responses, images, speech, embeddings, video, multipart audio uploads, and the Anthropic and Ollama paths.
- **Models:** Inference requests are serialized for the NPU, and `--idle-unload-minutes` / `TIINY_IDLE_UNLOAD_MINUTES` (15 by default, 0 disables) unloads models after a period without requests.
- **Models:** `GET /v1/models` lists the device models together with the `hf.co/` models of the Ollama backend, and `GET /v1/models/<id>` returns one model.
- **Models:** `hf.co/<owner>/<repo>[:<quant>]` model names on `/v1/chat/completions`, `/v1/responses` and the Anthropic adapter are served by the device's Ollama backend (`--ollama-port`).
- **Models:** New endpoints `POST /v1/rerank`, `POST /v1/fim/completions` and the JSONL batch API (`POST /v1/batch`, `GET /v1/batch/<id>`).
- **Models:** `response_format` with `json_schema` works with local models: the schema is added to the prompt (and passed to Ollama as a grammar), the reply is validated and repaired once, and a reply that is still invalid ends as `422`.
- **Models:** Tool calling for models without native tool support: the tools are described in the prompt, tool calls found in the reply text are returned as `tool_calls`, and a malformed tool call is repaired once.
- **Models:** `--mock-model` / `TIINY_MOCK_MODEL` adds the deterministic model `tiiny-mock` for OpenAI chat and Responses, Anthropic messages and Ollama chat, for tests without a device.
- **Models:** Vault retrieval can be added to a chat request with `X-Tiiny-RAG: vault` or `"rag": true`.
- **Models:** The pipeline runner (`GET`/`POST /router/pipelines`) chains chat, image and speech steps.
- **Anthropic API:** A Messages adapter serves `/anthropic/v1/messages` (also `/v1/messages` on an `anthropic.*` host), `/anthropic/v1/messages/count_tokens` and `/anthropic/v1/models` from local models, with streaming, `tool_use` / `tool_result` and Anthropic-shaped errors.
- **Anthropic API:** `claude-*` models are forwarded to the Anthropic API with `ANTHROPIC_UPSTREAM_API_KEY` from the bridge secrets for clients in `auto` or `cloud` route mode whose token has `cloud=true`; subscription OAuth tokens are refused.
- **Responses API:** `/v1/responses` in translate mode has the features of the chat path: model auto-load, `529` retry, token guardrails, fallback chain and `hf.co/` routing.
- **Access control:** Scoped client tokens (`--client-tokens` / `BRIDGE_CLIENT_TOKENS`, `name=token`) with optional per-client limits `rpm=`, `tpd=` and the `cloud=true` scope.
- **Access control:** Short-lived client tokens: `POST /router/tokens/ephemeral` and the CLI command `token [--ttl 1h] [--name <client>] [--cloud]`.
- **Access control:** A read-only kiosk token (`--kiosk-token` / `BRIDGE_KIOSK_TOKEN`) for status displays; it may only send GET and HEAD requests to a fixed list of status routes.
- **Access control:** The bridge captures the device token from `/manage/auth/*` replies, `POST /manage/auth/login` logs the bridge in to the device (with `"persist": true` the login is kept for the next start), and `--tiiny-password` / `TIINY_PASSWORD` logs in at start.
- **Usage statistics:** `/stats` reports usage per client, streamed usage, disconnect reasons, daily cloud usage with the budget and its reset time, and an estimate of the cloud cost avoided by local models (`TIINY_CLOUD_PRICE_PER_M`). An alert is sent at 80% and at 100% of the daily cloud budget.
- **Agents and MCP:** MCP server on `POST /mcp` and over stdio (`--mcp-stdio`, with `--mcp-url` for a remote bridge). Tools: `tiiny_health`, `tiiny_stats`, `tiiny_list_models`, `tiiny_model_control`, `tiiny_chat`, `tiiny_npu_status`, `tiiny_vault_query`, `tiiny_sys_status`, `tiiny_webapp_control`, `tiiny_generate_image`, `tiiny_tts`, `tiiny_model_test`, `route_set`, `agent_run`, `job_status`, `job_result`.
- **Agents and MCP:** Token-saving local tools for MCP clients: `local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm` and `local_agent_task`. File access is read-only, limited to one project root, and skips credential files.
- **Agents and MCP:** A server-side agent runtime: a multi-step tool loop available as the model `tiiny-agent` or `tiiny-agent:<name>` on `/v1/chat/completions` and `/anthropic/v1/messages`, as the MCP tool `agent_run`, the CLI command `agent` and the Telegram command `/agent`. Tool output is handed to the model as untrusted data.
- **Agents and MCP:** Agent definitions are data: `GET`/`POST /router/agents`, `GET`/`PUT`/`DELETE /router/agents/<name>`, `POST /router/agents/<name>/run`, the WebUI "Agents" tab, and nine editable built-in agents (`web`, `research`, `ops`, `briefing`, `model-scout`, `inbox`, `code-review`, `security-triage`, `telegram-assistant`).
- **Agents and MCP:** Each agent has a tool allowlist (default deny), an egress setting, a step limit and a nesting limit of 3; an agent may call an allowlisted `http_request` tool that refuses private addresses.
- **Agents and MCP:** Durable agent jobs under `/router/agents/jobs` (create, status, approve, deny, cancel, resume) are checkpointed in the state directory.
- **Agents and MCP:** Multi-agent patterns on `POST /router/agents/pattern`: `planner_worker_reviewer` and `debate_verify`.
- **Agents and MCP:** Agent run traces: `/router/agents/runs` as JSON, Markdown or an SSE replay of the steps, `POST /router/agents/runs/<id>/replay`, and `tiiny_agent_*` counters on `/metrics`.
- **Agents and MCP:** Agent interoperability: `/.well-known/agent.json` and `/a2a/tasks`, MCP `resources/list` and `prompts/list` for agents, and `/router/agents/tiiny-native`.
- **Local mode (Claude Code):** `tiiny-bridge cli local on [--for <duration>]`, `local off` and `local-install` add Claude Code hooks that answer prompts with the local model through bounded bridge sessions (`/router/local-session/<id>`) and read-only PC tools; answers and patches are written under `.tiiny/`. `TIINY_LOCAL_ON_FAIL=cloud` lets a prompt through when the bridge fails; the default is to block it.
- **Local mode (Claude Code):** The `claude-tiiny` launcher (`scripts/claude-tiiny`, CLI `claude-tiiny`) starts Claude Code against the bridge's Anthropic adapter without cloud or OAuth credentials in its environment.
- **Client configs:** `GET /router/client-config?client=<name>&model=<id>` generates ready-to-use configuration for `codex`, `claude`, `opencode`, `mcp`, `tiiny-desktop`, `aider`, `cline` / `roo`, `continue`, `zed`, `copilot`, `goose`, `gemini-cli`, `cursor`, `home-assistant`, `obsidian`, `kali` and `blackarch`, tuned to the context window of the selected model. Codex output can be a temporary profile (`mode=profile`, with `[profiles.tiiny-fast]`) or the default provider.
- **CLI:** Remote client mode (`tiiny-bridge --cli` or `tiiny-bridge cli`, with `--url`, `--token`, `--token-file`): `health`, `doctor`, `status`, `npu`, `stats`, `models`, `load`, `unload`, `unload-all`, `ask`, `agent`, `logs [--follow]`, `modeltest`, `hf-models`, `hf-pull`, `hf-del`, `client-config`, `codex-setup`, `route`, `use`, `token`, `power`, `apps`, `webapp-start`, `webapp-stop`, `about`, `donate`.
- **CLI:** `--version`, and the repository address in `--help` and in the start-up log.
- **WebUI:** An embedded single-page WebUI on `/` and `/ui` (`/cgi-bin/luci` redirects to it): live device and router status, device login, model lists with load, unload, delete and download, quick chat with system prompt, temperature and thinking controls, text-to-image, text-to-speech, embeddings and video playgrounds, OCR and speech-to-text with subtitle export, the Vault file manager and explorer, Tiiny Wi-Fi, device power and web apps, bridge settings, router Wi-Fi, WireGuard, DynDNS, firmware restore, live logs, and a catalogue of all endpoints.
- **WebUI:** HuggingFace search, file inspection and one-click import or pull, with a test and a delete action for `hf.co/` models.
- **WebUI:** Model Lab: run a test suite over several models and compare them in a sortable leaderboard.
- **WebUI:** A Routing panel for route modes and aliases, an Agents tab, a client configuration generator with copy and download, and a Telegram tab with an "Admin User IDs" field.
- **WebUI:** A read-only kiosk view (`?kiosk=1`) that hides every changing control and refreshes the status periodically.
- **WebUI:** The Pastel Night theme with a theme selector, and a language selector in the header.
- **WebUI:** A Support dialog with the donation addresses and QR codes, and a QR code for a new WireGuard peer, shown on request.
- **WebUI:** The page links a web app manifest (`/manifest.json`); `/sw.js` is served.
- **Translations:** An embedded message catalogue (`go-bridge/locales/<lang>.json`, English and Hungarian), `--lang` / `TIINY_LANG` for the default language, and public `GET /i18n` and `GET /i18n/<lang>.json`. The WebUI page title, tabs, section headings and main buttons, and the Telegram bot replies are translated. Adding a language is one JSON file; see [TRANSLATING.md](docs/TRANSLATING.md).
- **Telegram bot:** Device and router administration from the chat: `/health`, `/selftest`, `/logs`, `/router`, `/devices`, `/use_device`, `/npu`, `/running`, `/sysinfo`, `/sysstatus`, `/power`, `/apps`, `/webapp_start`, `/webapp_stop`, `/tiiny_reboot`, `/tiiny_shutdown`, `/autostart`, `/login`, `/wifi_status`, `/wifi_scan`, `/wifi_connect`, `/router_wifi`, `/vpn`, `/wg_setup`, `/wg_peer`, `/dyndns`, `/settings`, `/set`, `/restart`, `/client_config`, `/errors`, `/report`, `/about`, `/donate`.
- **Telegram bot:** Model commands: `/unload_all`, `/hf_models`, `/hf_pull` (with progress messages), `/hf_ask`, `/hf_del`, `/benchmark`, `/testmodel`, `/research`, `/agent`, `/embed`.
- **Telegram bot:** Media: `/img` sends a generated image, `/tts` sends speech, `/vault` asks the Vault, `/vault_files` lists it; a photo sent to the bot is read by the vision model and a voice or audio message is transcribed.
- **Telegram bot:** Per-chat conversation memory with `/new`, `/system`, `/model`, `/regenerate`, and prompt presets with `/preset` and `/presets`.
- **Telegram bot:** An inline `/menu`, and Confirm / Cancel buttons before destructive commands (`/unload_all`, `/tiiny_reboot`, `/tiiny_shutdown`, `/power off`, `/restart`, `/router_wifi off`, `/hf_del`, `/route`).
- **Telegram bot:** An admin list (`--tg-admin-users` / `TELEGRAM_ADMIN_USERS`, also `admin_users` on `POST /router/telegram`). Admin commands are accepted only from an admin and only in the private chat with the bot; without the list every allowed user is an admin.
- **Telegram bot:** A pinned status message per admin chat, edited at most once a minute and only when a value changed, with Refresh, Models and Logs buttons.
- **Telegram bot:** Forwarded text, photos, voice messages and text documents get a menu of actions: summarize, translate, extract tasks, explain, save to the Vault, draft a reply.
- **Telegram bot:** Replies use the sender's Telegram language when a translation exists, otherwise the bridge default language.
- **Telegram bot:** The command list is registered with Telegram at start, and `GET`/`POST /router/telegram` and `POST /router/telegram/command` configure and drive the bot over HTTP.
- **Telegram Serverless:** `tgcloud-bot` stores the bridge address and token with `/setup`, forwards commands and inline buttons to the bridge, answers inline queries through it, confirms dangerous commands, removes duplicate updates, queues requests while the bridge is unreachable and retries them, and reports bridge outages and recoveries to the admin chat.
- **Telegram Serverless:** A Mini App with Dashboard, Chat, Models and Approvals tabs, and per-chat settings, history and usage records.
- **HuggingFace:** Hub search and file listing (`GET /router/hf/search`, `GET /router/hf/files`).
- **HuggingFace:** The device's native importer through the bridge: `/api/v1/models/import*` is passed to the device, with the aliases `/router/hf/import`, `/router/hf/import/toolkits`, `/inspect`, `/status`, `/jobs`, `/config`, `/events` and `/residuals`; import progress is streamed.
- **HuggingFace:** GGUF models through the device's Ollama backend: `GET /router/hf/ollama/status` and `/models`, `POST /router/hf/ollama/pull` (progress is streamed by default), `DELETE /router/hf/ollama/delete` and `POST /router/hf/ollama/chat`. The backend is started on demand.
- **HuggingFace:** A compatibility check before a download: `POST /router/hf/resolve`, `GET /router/hf/compatible`, `POST /router/hf/ollama/sharded` and `GET /router/models/library`. A pull is refused when the file is larger than `--ollama-max-model-gb` (30 by default).
- **HuggingFace:** `scripts/gguf-merge-import.sh` merges the parts of a sharded GGUF file on a PC. The bridge has no upload path for the merged file: `POST /router/hf/ollama/pull-url` answers `501` and the CLI command `hf-upload` only prints that it is unavailable.
- **Model tests:** A sequential test runner (`POST /router/modeltest`, progress as SSE) with the suites `smoke`, `multilingual`, `coding`, `coding-agent` and `reasoning`; results as a leaderboard in JSON, Markdown or CSV, with a comparison against an earlier run that lists new failures.
- **Research:** `POST /router/research` starts a job that searches the web and has the local model summarise the results; `GET /router/research/<id>` returns the report.
- **Automation:** Prompt presets (`/router/presets`, with the built-in presets `concise`, `coder` and `security_audit`) and outgoing webhooks (`/router/webhooks`).
- **Router admin:** OpenWrt management from the bridge: `/router/info`, `/router/selftest`, `/router/settings`, `/router/autostart`, `/router/wifi`, `/router/vpn` (WireGuard server set-up and peer configs), `/router/dyndns`, `/router/transport`, `/router/time`, `/router/token`, `/router/config/export` and `/router/config/import`, `/router/factory-reset`, `/router/upload-sysupgrade` and `/router/upload-tplink`. At most two admin requests are handled at once.
- **Router admin:** A web app proxy on `/webapp/<port>/...` for the web apps running on the device (HTTP and WebSocket), except the private OpenWebUI port.
- **Router admin:** Self-signed HTTPS (`--tls-auto` / `BRIDGE_TLS_AUTO`, the certificate is kept under `/etc/tiiny-bridge/`) and a DynDNS updater for DuckDNS and dynv6 (`--dyndns-provider`, `--dyndns-domain`, `--dyndns-token`).
- **Device link:** Device discovery (`GET /router/devices`, `POST /router/devices/select`): the configured address and the peer of a directly connected USB link are selected automatically; other hosts that answer the scan are listed for the admin to choose.
- **Device link:** USB to Wi-Fi failover with hysteresis: three failed USB probes switch to Wi-Fi, five successful probes and 60 seconds switch back.
- **Device link:** TiinyOS desktop compatibility (`--tiinyos-compat`): a discovery relay on UDP `39217` and relays for `/device.json`, the virtual hosts with WebSocket, and the upgrade port. The TCP relays listen on loopback by default.
- **Observability:** Levelled logs in a memory ring (`--log-level`, `--log-lines`; 250 lines or 128 KiB by default): `GET`/`DELETE /router/logs`, `POST /router/logs/level`, a live stream on `/router/logs/stream`, a diagnostic report on `/router/logs/report`, an audit trail on `/router/audit`, Prometheus metrics on `/metrics`, and an `X-Tiiny-Request-Id` on every reply.
- **Observability:** `/health` reports the device link, the component health registry (device link, device login, pinned model, OpenWebUI, clock, DynDNS, memory, tmpfs, Telegram), `openwebui_auth_ok` and the repository address; `GET /router/about` returns the project information and donation addresses.
- **Resilience:** Background jobs and request handlers recover from panics: the panic is counted, a crash record is written to the state directory, long-running loops restart with a growing delay, and the client receives a normal `500` error.
- **Resilience:** A circuit breaker per upstream opens after five failures, answers `503 circuit_open` at once and lets one probe through after 30 seconds. With a fallback chain the next model answers instead and the reply carries `X-Tiiny-Degraded`.
- **Resilience:** Component probes repair what they can, at most three times an hour per component, and send one alert per incident.
- **Build and deployment:** `WITH_WIREGUARD=1` and `WITH_MDNS=1` options and the `kmod-usb-net-cdc-ncm` driver in `build-openwrt-wr1043nd-v1.sh`; `scripts/setup-direct-lan-pc.sh` for a PC connected straight to the router; `scripts/router-restore.sh` for factory reset and firmware restore; `scripts/preflight.sh`, a read-only firewall and exposure check to run on the router.
- **Build and deployment:** `build-openwrt-wr1043nd-v1.sh` fails when the sysupgrade image is larger than the firmware partition (`FIRMWARE_PARTITION_SIZE`, default 8,192,000 bytes), prints the space left for the overlay and warns below 512 KiB, checks an existing image with `--check-image FILE`, prints its work directory (`WORK_DIR`) and documents its settings in `--help`; `--dry-run` prints the first-boot script the image will contain.
- **Build and deployment:** `scripts/test-build-script.sh` tests the firmware build script offline with stub tools; `scripts/verify.sh` and CI run it.
- **Verification:** `scripts/verify.sh` (stage 4b) and CI also run `go vet` and the unit tests with `GOARCH=386`, so integer truncation that only happens on the 32-bit router fails a test on the development host. `docs/tasks/BUDGET.md` records the router readiness numbers (sizes, RSS, test counts under qemu-mips).
- **CLI:** `hf-pull --skip-preflight <hf.co/owner/repo[:quant]>` pulls a model whose size the bridge cannot verify.
- **Agents:** `/router/agents/pattern` replies include `tools_unavailable`, one entry per step with its agent and the tools it could not use; the Telegram `/agent` reply ends with a line naming the tools the run could not use.
- **Agents:** An opt-in agent scheduler (`--agent-scheduler` / `TIINY_AGENT_SCHEDULER=true`, off by default because each run takes the single inference slot, also switched by `POST /router/settings`) makes the `schedule:hourly` and `schedule:daily:HH:MM` triggers fire. `--schedule-utc-offset` / `TIINY_SCHEDULE_UTC_OFFSET` (`+01:00`, `-05:30`; default `+00:00`) sets the fixed offset for schedule times, and a bad offset stops the bridge at start. The monitor loop runs one scheduled job at a time, never while the inference slot is busy (a due run waits up to 30 minutes), skips schedules while the clock is not set, keeps approvals required, and lists the last 32 runs under `scheduled` in `GET /router/agents/runs`.
- **Agents:** Event triggers fire under the same scheduler rules: `event:device_down` when the device misses three probes on every link or the bridge fails over from USB to Wi-Fi, `event:device_up` when it answers again or fails back, and `event:health_incident` when a component incident opens, once per occurrence.
- **Telegram bot:** When a scheduled or event agent run ends, also by a denied, cancelled or expired approval, the admins' private chats get one short message with the trigger, the agent, the outcome and the job ID (English or Hungarian). A run waiting for approval expires after 24 hours, so an unanswered approval no longer blocks its trigger.
- **Usage statistics:** The token counters, per-client usage, the day's cloud-budget counters with their "alert already sent" flags, the client `tpd=` quota windows and a 48-hour and 35-day usage history survive a restart. They are saved to `token-stats.json` in the private state directory at most once an hour (only when something changed) and on a graceful stop, and the file stays under 16 KB. While the system clock is unset, restored cloud-budget counters are kept and no usage is filed under 1970.
- **Usage statistics:** `GET /stats/history?range=hours|days` returns the usage of the last 48 hours or 35 days (requests, local tokens, cloud input and output tokens, errors) as buckets, oldest first; it is gated like `/stats`.
- **Telegram bot:** `/usage week` lists the last seven days of usage, one line per day (requests, local tokens, cloud tokens).
- **CLI:** `tiiny-bridge stats --days N` (1 to 35) prints the daily usage of the last N days as a table.
- **Automation:** Prompt presets and outgoing webhooks changed through `/router/presets` and `/router/webhooks` survive a restart. They are saved to `presets.json` and `webhooks.json` (mode `0600`) in the private state directory; on load every entry passes the same rules as the API (32 presets, 16 webhooks, URL and SSRF checks). The files are capped at 128 KiB and 64 KiB to fit the router's flash: a change that would pass the cap answers `507` (`preset_storage_full` / `webhook_storage_full`) and a larger file is ignored at start.

### Changed
- **Proxy:** The request body cap is configurable with `--max-body-bytes` / `TIINY_MAX_BODY_BYTES` (default 4 MiB, 1 MiB in the OpenWrt init script). A larger body answers `413 request_too_large`, also on the cloud routes and before any queue when `Content-Length` already says so. In route mode `cloud`, bodies streamed to the cloud unread keep a 4 MiB cap.
- **Proxy:** A request the guardrails leave unchanged is forwarded byte for byte, a changed one is encoded once, the request copies are released before the reply is read, and a buffered JSON reply is decoded once.
- **Inference queue:** `/v1/responses` in translate mode and `--web-tools` chats wait for the inference slot before they read the request body, and `/anthropic/v1/messages` bodies share an in-flight budget the size of the body cap, so queued requests no longer hold their bodies in memory.
- **OpenWrt:** The init script sets `GOMEMLIMIT=8MiB` instead of `14MiB`, below the memory the router has free, so the Go soft limit pushes back before the kernel's OOM killer acts.
- **Build and deployment:** `build-openwrt-wr1043nd-v1.sh` builds the bridge in the pinned `golang:1.22-alpine` container (`GO_IMAGE`) by default and prints the Go version; the host `go` is used only with `GO_BUILD=host`. An unknown argument is an error.
- **Telegram bot:** A detached job (`X-Tiiny-Telegram-Chat-ID`) may run for twice the request timeout like a bot handler; one that runs out of time sends the "took too long" message under its job id.
- **Agents:** Errors from `/router/agents/*` and `/a2a/tasks` use the OpenAI error shape, and their `405` replies name the accepted methods in `Allow`. A deny or cancel of a job that has already finished answers `409 job_finished` and leaves its result alone.
- **Anthropic API:** A local `/anthropic/v1/messages` model reply carries `X-Tiiny-Served-By: local:<model>` for every model name, as on `/v1/chat/completions`.
- **Routing:** `GET /router/route` and the WebUI Routing panel list every client named in `BRIDGE_CLIENT_TOKENS`, also before a route was stored for it; token values are never listed.
- **WireGuard:** `add_peer` on a host without `uci` answers `503 wireguard_unavailable` instead of a config and QR code for a peer that was never registered.
- **Install:** The systemd unit no longer passes `--responses-mode translate`, so `TIINY_RESPONSES_MODE` from `/etc/tiiny-bridge.env` takes effect; the default stays `translate`.
- **WebUI:** The page is regrouped into seven tabs (Overview, Models, Chat, Media, Connect, Network, System) with everyday tasks first, advanced controls and raw JSON folded into sections, readable status tiles on the overview, one consistent layout that works on a phone, and language, theme and token behind a Settings button. Every label is translatable, and the Hungarian catalog covers the whole page.
- **WebUI:** The hand-written route catalog and MCP tool list are gone; the page points to the route table in `SPEC.md` and to the server's own `tools/list`.
- **Telegram bot:** `/help`, the command menu and the pinned dashboard are filtered by role: non-admins see the user-level commands only, and the last error line and the Logs button only appear in admin chats. Admin commands appear in Telegram's command menu only in admin chats. `/about` is open to all users.
- **Telegram bot:** A handler may run for twice the request timeout; when that passes, the user gets a "took too long" message instead of nothing.
- **Routing:** Callers without a client token have fixed client names: a request with the admin bridge token is `admin` unless it sends `X-Tiiny-Client`, the CLI sends `cli`, the WebUI `webui` and the Telegram bot `telegram`; on a bridge without tokens the header is honoured and a caller without it is `local`. These names are always listed by `GET /router/route` and in the WebUI Routing panel, so their route can be set.
- **Routing:** The `403` for a `claude-*` model in `local` route mode names the client whose route has to change.
- **Settings:** The responses mode is saved as `TIINY_RESPONSES_MODE`, which the shipped init script forwards instead of passing `--responses-mode translate`.
- **Routing:** `claude-*` models on `/anthropic/v1/messages` reach the cloud only for a client in `auto` or `cloud` route mode. In the default `local` mode they are refused with `403`, unless a per-client alias maps them to a local model.
- **Web tools:** `--web-tools` chats are run by the agent runtime (the built-in `web` agent) and can be streamed.
- **Device link:** The bridge no longer selects a device because a host answered the LAN discovery broadcast, and `/health` reports the state recorded by the monitor loop instead of probing the device.
- **Router admin:** `POST /router/wifi` needs an explicit `"enabled"` and, to switch the radio off, `"confirm": "WIFI_OFF"`.
- **Router admin:** `POST /router/settings` changes only the fields it names.
- **Router admin:** The OpenWrt init script sets `GOMEMLIMIT=14MiB` and `GOGC=50`, listens on `127.0.0.1:11435` by default, and starts only `/usr/bin/tiiny-bridge` (or `TIINY_BRIDGE_BIN`).
- **HuggingFace:** A pull whose file size cannot be checked on HuggingFace is refused with `409 hf_preflight_unverified` unless the request carries `"skip_preflight": true`.
- **Telegram bot:** Replies that were hard-coded in Hungarian are English by default; `--lang hu` makes Hungarian the default again.
- **Telegram bot:** `/route` needs an explicit client name and a confirmation.
- **Telegram bot:** Messages are split by UTF-16 length at line breaks, so long replies are not cut inside a character.
- **Telegram Serverless:** The bridge address and token are no longer placeholders in the code; they are stored with `/setup <https-url> <token>`, and every bridge call fails with a set-up message until they are.
- **Router admin:** `/router/pipelines` answers its errors in the OpenAI error shape (`invalid_json`, `pipeline_steps_required`, `too_many_steps`, `pipeline_step_failed`; a failed step keeps the steps that ran in `steps`), and other methods get `405` with `Allow: GET, POST`.
- **Model tests:** A rerun while another run is active (`409 modeltest_busy`) and a regression request without a baseline (`400 baseline_not_found`) answer in the OpenAI error shape. `DELETE /router/modeltest/<id>` on a finished run answers `409 modeltest_finished` and keeps its status; only a running run is cancelled.
- **Research:** At most two research jobs run at once; a further `POST /router/research` (also Telegram `/research`) answers `429 research_busy` with `Retry-After`, and the job list never drops a running job.
- **Telegram Serverless:** Bridge errors in chats, button answers and inline results are short (the status and the bridge's error message, cut to 150 characters); the full reply goes only to the log, a failed inline query shows a generic "unavailable" text, and a failing button no longer keeps loading.

### Removed
- **Prototype:** The Python prototype `bridge.py`. The Go bridge is the only implementation and the repository contains no Python.

### Fixed
- **Tokens:** The `--max-output-tokens` cap holds on the 32-bit router build for `max_tokens`, `max_output_tokens` and `options.num_predict` values beyond 2^31, which used to wrap to a small number and were forwarded uncapped.
- **Adapters:** On the 32-bit router build, out-of-range JSON numbers (Anthropic `max_tokens`, agent and MCP `max_tokens`, streamed tool-call indexes, model context windows) clamp to 2147483647 instead of wrapping; a tool call with index 2^32 no longer merges into tool call 0, and the default auto-compact limit of a huge context window no longer overflows.
- **Tokens:** Trimming to `--max-context-chars` takes linear time; a long history of short turns no longer costs O(n^2) JSON encodes while the inference slot is held.
- **Structured output:** A schema `pattern` shared by many array items is compiled once per validation, and at most one compiled pattern is kept alive.
- **Client quotas:** The per-request quota check reads the client's token total directly instead of building the whole `/stats` snapshot.
- **Router guide:** The TL-WR1043ND v1 guide no longer packs the binary with UPX (a UPX binary unpacks into about 9.8 MB of RAM, more than the router has free) and warns never to build 32-bit targets with `-gcflags=all=-l`.
- **Build and deployment:** An image built with `build-openwrt-wr1043nd-v1.sh` no longer turns off Wi-Fi and LAN DHCP or resets the hostname after a `sysupgrade` that keeps settings; these defaults apply only on a first install, marked by `/etc/tiiny-bridge/first-install-done`.
- **Telegram bot:** A slow detached job still delivers its answer when it ends close to its deadline.
- **Telegram bot:** The `/menu` and `/start` keyboard shows the Logs and Benchmark buttons only to an admin in a private chat, and the Benchmark button is refused for other users.
- **CLI:** The remote CLI reads at most 4 MiB of a reply and reports a larger one as an error; `logs --follow` streams line by line with at most 256 KiB per line and exits 1 when the stream breaks.
- **CLI:** `codex-setup` writes nothing and says so when the config already has `[profiles.tiiny]`, and says "Wrote new" without a backup note when it created the file.
- **Agents:** A deny or cancel that lands after an approval but before the job starts is no longer overwritten; the job stays cancelled and does no work.
- **Agents:** The (still unwired) PC runner starts its command through the guarded system-command path, stops it when the request ends and caps its output.
- **Anthropic API:** Local error replies no longer carry `X-Tiiny-Served-By`.
- **WireGuard:** QR codes have the 4-module quiet zone the QR standard requires.
- **Documentation:** The TL-WR1043ND v1 guide describes upgrading with kept settings and the image size check; `SPEC.md` 7.3 describes web tools as runs of the built-in `web` agent.
- **WebUI:** The page names itself as client `webui`, and the Routing panel lists clients that are still in the default mode, so their route can be set.
- **WebUI:** The kiosk view sends no protected request until a kiosk token is stored, so it no longer throttles its own address.
- **WebUI:** Script-built texts follow a language switch at once; speech generation and the model-test export report network failures; the Agents tab shows which tools a run did not get; the Copy buttons work over plain HTTP; a route without a time limit shows "No expiry".
- **Telegram bot:** A reply was lost when a request waited long for the inference slot or a cold model start.
- **Telegram bot:** `/interrupt`, `/status`, `/menu`, `/help` and button presses are answered while chat messages hold every handler.
- **Telegram bot:** `/hf_del` works after the confirmation (it sent the wrong field name); `/start` works; bare commands answer with their usage; `/help` lists every command; `/cmd@botname` is recognised.
- **Telegram bot:** Pressing a forward action repeatedly no longer starts one waiting job per press.
- **Telegram bot:** Failed keyboard, button-answer and command-menu calls are retried after a rate limit and logged; the bot shows "typing" while a request is processed.
- **Models:** A device reply over the size limit is reported as an error instead of being cut silently; the image and speech MCP tools report the real size and the chat tools accept answers up to 1 MiB.
- **Agents and MCP:** Agent jobs waiting for approval are bounded (the newest 20; they expire after 24 hours with status `expired`).
- **Agents and MCP:** Approving an `ops` job unlocks `tiiny_model_control`; file agents say "file tools are unavailable: set TIINY_MCP_ROOT" instead of answering from nothing.
- **Routing:** The WebUI, the CLI and a bridge without tokens could not leave `local` route mode, because they had no stable client name.
- **Models:** A small nested JSON schema could keep structured-output validation, and the inference slot, busy for an exponential time; one validation run is now capped at 50,000 steps and stops when the request ends.
- **Models:** A failed structured-output repair call no longer replaces the model's reply with the repair call's error.
- **Responses API:** `/v1/responses` read upstream replies without a size limit; replies above 4 MiB are now refused with `502 upstream_response_too_large`.
- **Models:** `/v1/fim/completions` returned `401` for clients that authenticate with `x-api-key`.
- **Routing:** Error replies on `/v1/chat/completions` and from the cloud passthrough no longer carry `X-Tiiny-Served-By` or `X-Tiiny-Degraded`.
- **Access control:** Requests without any token (for example the kiosk view before its token is entered) no longer throttle the whole address.
- **Access control:** On a bridge without tokens, admin-only MCP tools were refused although agent runs were already treated as admin.
- **Router admin:** The OpenWrt init script forwards `TIINY_INSECURE_NO_AUTH`, `TIINY_LANG`, `TIINY_MCP_ROOT`, `TIINY_CLOUD_DAILY_TOKEN_BUDGET`, `TIINY_CLOUD_PRICE_PER_M`, `TIINY_FALLBACK_CHAIN`, `TIINY_MODEL_MAP`, `TIINY_VISION_MODEL` and `BRIDGE_LOG_LEVEL`; before, these could not be set on the router.
- **Routing:** A request for a model that is not installed no longer unloads every running model; models are swapped only for a model the device lists.
- **Routing:** A model that the device reports as still loading is no longer treated as running, and the bridge waits up to 120 seconds for a model to load.
- **Routing:** Model fallback no longer triggers on error texts that contain "oom" inside another word.
- **Routing:** The per-client daily token quota (`tpd=`) resets every 24 hours instead of never.
- **Routing:** Cloud route mode no longer refuses local-only paths such as uploads and management calls.
- **Routing:** Streamed cloud replies, Anthropic prompt-cache tokens and streamed OpenAI calls are counted against the daily cloud budget.
- **Routing:** Client disconnects no longer count as upstream failures for the circuit breaker, and a half-open probe that never reports back is released after one minute.
- **Proxy:** Audio, image and file replies are streamed to the client instead of being read into memory; JSON replies above 4 MiB are passed through unchanged and upstream error bodies are read up to 256 KiB.
- **Proxy:** Only routes that stream their body skip the 4 MiB request limit; `/v1/audio/speech` was read without a limit.
- **Proxy:** A streamed upload that meets an expired device token is no longer repeated with an empty body; the bridge renews the token and answers a retryable `503`.
- **Proxy:** A client that leaves while the bridge waits to retry a `529` is recorded as a `503` with a disconnect entry, and a client that leaves a proxied stream is no longer recorded as a bridge panic.
- **Proxy:** Calls to the device control plane read at most 4 MiB and time out after 5 minutes when the caller has no deadline.
- **Proxy:** The `voice` field is removed for the Base TTS model, which rejects it.
- **Responses API:** In translate mode `function_call` input items become tool calls; `tool_choice`, `top_p`, `seed`, `stop`, the penalties, `parallel_tool_calls`, `user` and `text.format` are forwarded; requests without `input` or a model get a `400`; `output` is never `null`; streaming emits the complete event sequence with usage, and a truncated stream ends with `response.failed`.
- **Anthropic API:** In streams from local models, text after a tool call uses its own block index, blocks stop in index order, and a failed upstream stream ends with an `error` event.
- **Anthropic API:** Tool results are placed before the user text, images inside tool results become a placeholder, and context trimming never starts on a tool message without its call.
- **Structured output:** Schemas with local `$ref` are validated, schemas with unsupported keywords are not enforced, and tool-call replies are not treated as schema violations.
- **Tool calling:** Only a broken tool call is repaired, the original reply is kept when the repair fails, and replies are rewritten into `tool_calls` only for requests that sent tools.
- **Agents and MCP:** Agent runs no longer hold the inference slot across tool calls, which blocked `local_*` tools, `tiiny_chat` and nested agents until the run timed out.
- **Agents and MCP:** `tiiny-agent:` chats pass the conversation, the system prompt and `max_tokens` to the agent, return an error when the run fails, and report a run that reached its step limit as incomplete.
- **Agents and MCP:** Agent traces and job records have a size limit, at most 20 finished jobs are kept, one model reply runs at most four tool calls, and inline input of `local_llm` and `local_log_digest` is limited to 64 KiB.
- **Agents and MCP:** MCP notifications get no reply, parse and batch errors follow JSON-RPC, the stdio proxy answers with the request id, device tools report failures as errors, and `tiiny_vault_query` sends its query.
- **Agents and MCP:** Admin-defined agents survive a restart.
- **Local mode (Claude Code):** The `git_log` tool works, a corrupt local-mode state file blocks the prompt instead of letting it go to the cloud, `local-install` merges with existing hooks and refuses settings it cannot parse, and session trimming keeps the task and whole tool-call groups.
- **HuggingFace:** OpenWebUI credential rotation no longer locks the bridge out when the password update is lost, rejected or answered with an error: the previous and the pending password are kept until a sign-in proves one, concurrent first requests rotate once, and the bridge signs in again when its session is refused.
- **HuggingFace:** Import errors from the device keep their status and content type, an error sent with status `200` becomes `409`, and the optional `toolkit_id`, `hf_token` and `force` fields are passed on.
- **HuggingFace:** An open log stream or import event stream no longer blocks model pulls; each kind of long request has its own limit.
- **Router admin:** Firmware uploads are streamed straight to the image file instead of being spooled in `/tmp`; a rejected image is removed and a second upload during a flash is refused with `flash_in_progress`.
- **Router admin:** Settings saved from the WebUI, the CLI or Telegram survive a restart, and a setting the init script cannot carry is reported as not saved.
- **Router admin:** Router Wi-Fi switching reverts the configuration when a step fails and reports the real state.
- **Router admin:** WireGuard set-up reports failed commands; `add_peer` no longer returns a configuration for a peer that was not added.
- **Router admin:** WireGuard QR codes were unreadable and now scan.
- **Router admin:** Admin errors use the OpenAI error object, research jobs end as failed when the model call fails, and job lists are copies taken under the lock.
- **Device link:** The pinned-model watchdog backs off after a failed start, limits forced reloads to three in a row and leaves a busy device alone.
- **Telegram bot:** Inline buttons work in webhook mode.
- **Telegram bot:** Media is streamed with stated limits (photo 2 MiB, audio and speech 8 MiB, forwarded text document 128 KiB); at most two detached jobs run at once (`429` beyond that, `413` for a body over 512 KiB).
- **Telegram bot:** Each update has its own deadline and at most four are handled at once; when busy the bot says so.
- **Telegram bot:** Sending honours Telegram rate limits, an empty answer is sent as "(empty reply)", and polling backs off from 3 seconds to 2 minutes after errors.
- **Telegram bot:** Admin commands such as `/settings`, `/router`, `/logs` and `/vpn` work whatever address the bridge listens on.
- **Telegram bot:** `/vault` sends the question to the device, `/logs` filters are escaped, and `/load` reports a failed start.
- **Telegram bot:** The pinned status message is kept across restarts instead of being posted again.
- **WebUI:** Destructive actions ask for confirmation, also in browsers without `<dialog>`.
- **WebUI:** A failed request is shown in its panel instead of "Loading...", overview panels load independently, and the kiosk refresh pauses in a hidden tab.
- **WebUI:** Forms no longer overwrite stored settings with blanks when the current values could not be loaded.
- **WebUI:** The live log stream and the report, Vault backup and Vault file downloads send the bridge token.
- **WebUI:** "AC Power ON" sends its request body, generated speech plays again, and every control has an accessible name.
- **Scripts:** `setup-direct-lan-pc.sh` no longer leaves `/etc/hosts` unreadable for normal users, `router-restore.sh` checks board and checksum before flashing, and `gguf-merge-import.sh` handles file names with spaces.
- **CLI:** `codex-setup` reports its result and keeps top-level TOML keys at the top level; `hf-del` sends the field the bridge reads.
- **Telegram bot:** Speech-to-text reports a translated error when the device answers with an error status or an empty transcript, instead of using the error reply as the transcript, so "Save to Vault" on a forwarded voice note no longer stores the device error.
- **Routing:** A Vault error no longer goes into the model prompt as "Vault KB Context": the request goes on without Vault context and the error is logged, and a pipeline's vault step fails with the error instead of handing it to the next step.
- **Agents and MCP:** `tiiny_generate_image` and the pipeline image step pick a `text-to-image` model when no model is given, as Telegram `/img` and the WebUI do, instead of a running vision/OCR model.
- **Agents and MCP:** `local_draft` refuses more than 16 `context_paths`, more than 256 KiB of context or a task over 64 KiB with a clear error instead of building a prompt that could exhaust the router's memory; a path listed twice is read once.
- **Agents:** Agent runs, `tiiny-agent:` models and `--web-tools` chats on `hf.co/` models sign in to OpenWebUI with its own session (again once after a refused session) instead of sending the Tiiny device token, so they no longer fail with `401`.
- **Research:** A research job whose model call returns no answer ends as failed ("model call returned an empty answer") instead of storing the raw reply as its report.
- **Web tools:** `web_fetch`, `web_search`, agent `http_request`, webhook deliveries and HuggingFace lookups share one small connection pool (at most 4 idle connections, kept 30 s) instead of keeping one open connection per call for 90 s.
- **WebUI:** `HEAD /` and `HEAD /ui` answer `200` like GET, so kiosk displays and uptime checks no longer see the page as down; other methods on the WebUI, `/manifest.json` and `/sw.js` get `405` with `Allow: GET, HEAD` and a JSON error body.
- **Local mode (Claude Code):** The hook and `local on`/`off`, `local-status` and `local-session-start` find `.tiiny/local-mode` in parent directories and from `CLAUDE_PROJECT_DIR`, so local mode no longer switches off silently and sends prompts to the cloud after the session moves into a subdirectory; `local off` removes every state file found that way.
- **Local mode (Claude Code):** The prompt hook stops after 270 s and applies `TIINY_LOCAL_ON_FAIL` (block by default) before Claude Code's 300 s hook timeout; it cuts each tool output to 32 KiB and a turn to 512 KiB, so a turn with many large reads no longer fails as "invalid local session JSON"; a new patch or long answer never overwrites an earlier one.
- **WireGuard:** A new peer without `allowed_ip` gets the next free address in the wg0 subnet instead of `10.66.66.2/32`, which took over the tunnel of the device added before it; an address that overlaps another peer or the router answers `409 wireguard_address_in_use`, a full subnet `409 wireguard_subnet_full`. The WebUI "Add a device" form leaves Allowed IP empty so the bridge picks the address.
- **Router admin:** VPN and Wi-Fi changes sent at the same time no longer mix their `uci` changes (a revert could wipe the other request's half-staged peer, or commit a peer without its key while answering `200`), and a network, firewall or Wi-Fi reload that hangs is stopped after 60 seconds, so the change is reverted and later VPN and Wi-Fi requests (Telegram `/wg_peer`, `/wg_setup`, `/router_wifi` included) no longer wait for ever.
- **Router admin:** Saving the DynDNS settings while the bridge runs no longer races with the update loop, the WireGuard endpoint, `/health` or the Telegram secret scrubber. `POST /router/dyndns` accepts only an ASCII host name (`xn--` form for international names, else `400 invalid_dyndns_domain`), and a non-ASCII domain saved earlier no longer stops the bridge at start with TLS-auto on.
- **Router admin:** The TLS-auto self-signed certificate is made anew when it no longer matches its key, ends within 30 days or does not name the local and DynDNS domains; the bridge checks it at start and once a day and serves the new one without a restart.
- **Device link:** The `/device.json` relay replaces the box's IP with the router's only where it is a whole address, so a longer address such as `172.29.41.121` is no longer corrupted when the box is `172.29.41.12`.

### Security
- **Telegram bot:** Health incidents, auth lockouts and cloud budget alerts go only to the private chats of the bot admins (`TELEGRAM_ADMIN_USERS`, or every allowed user when that list is empty), no longer to every allowed user.
- **Telegram bot:** `/research` and other in-process requests of a user who is not a bot admin no longer run an agent model with admin privilege, also when the research job continues in the background.
- **Telegram bot:** A user who is not an admin can no longer select a `tiiny-agent:` model with `/model`, and the bot's chat requests for such a user never run agents with admin privilege.
- **Telegram bot:** A refused `/login`, `/dyndns` or `/wifi_connect` (group chat or non-admin) has its secret-bearing message deleted, and the reply says whether that worked.
- **Access control:** `--lan-passthrough` and `/webapp/<port>/` no longer send the caller's bridge token to the device.
- **Agents and MCP:** The MCP tool `tiiny_health` reports the recorded state, like `/health`, instead of probing the device and starting discovery for any client token.
- **Access control:** The bridge refuses to listen on a non-loopback address without an admin bridge token (opt-out: `TIINY_INSECURE_NO_AUTH=true`). The systemd unit listens on loopback by default.
- **Access control:** Admin routes (`/router/*` except `/router/about`, the device's system paths and `unload_all`) are accepted only from loopback, private, link-local and CGNAT (Tailscale) source addresses, and only with the admin bridge token. Client, kiosk and ephemeral tokens are refused there, also when no admin token is configured.
- **Access control:** Repeated authentication failures from one address are slowed down from the tenth failure within five minutes and locked out for 15 minutes after the fiftieth, with `429 auth_throttled` and `Retry-After`. Loopback is exempt, a valid token refused on an admin route does not count, and each lockout sends one Telegram alert.
- **Access control:** `X-Tiiny-Client` is honoured only on requests with the admin token.
- **Access control:** The bridge never logs in to the device with a credential sent by a client. An expired device token is renewed once from `TIINY_PASSWORD` and the request is repeated.
- **Access control:** Once any bridge, client or kiosk token is configured, a caller's `Authorization` / `x-api-key` is not forwarded to the device or another upstream; a subscription OAuth token is never forwarded.
- **Access control:** Client tokens can no longer reach the device's system endpoints through `/manage/auth/sys/...` or `/manage/wifi/sys/...`, and control-plane paths with empty or dot segments are rejected with `400`.
- **Access control:** `/v1/batch` items run with the caller's own token, so its quota, cloud scope and usage accounting apply.
- **Access control:** Cloud route mode checks the `cloud=true` scope, the daily budget and a fixed list of paths before a request leaves the bridge.
- **Proxy:** JSON request bodies are limited to 4 MiB, stream lines parsed for usage to 32 KiB, and a request with WebSocket upgrade headers no longer bypasses the proxy pipeline: only GET upgrades are tunnelled, to the rewritten path and with the device token.
- **Proxy:** Every reply carries HTTP security headers.
- **Agents and MCP:** On `POST /mcp` a client or ephemeral token may call only the read-only tools; every other tool, including the `local_*` tools and unknown names, needs the admin bridge token.
- **Agents and MCP:** An agent run has the privilege of its caller, and tools listed in an agent's `approvals` run only inside a durable job that an admin approved. A denied or finished job cannot be approved (`409 job_not_waiting`).
- **Agents and MCP:** An agent run uses the strictest of `--offline`, the caller's route mode and its parent agent as network policy; nested runs, patterns and durable jobs inherit it, and `http_request` does not follow a redirect off its allowlisted host.
- **Agents and MCP:** The `local_*` file tools are refused on the HTTP server and in agent runs unless `TIINY_MCP_ROOT` names a directory; `/` is never accepted, and `/proc`, `/sys`, `/dev`, credential files, FIFOs and devices are skipped.
- **Agents and MCP:** Durable job ids are random, a client sees only its own jobs, and stored tasks, errors and tool outputs are redacted for common secret names.
- **Agents and MCP:** Tool output cannot close its untrusted-data wrapper; local-session tool results and multi-agent worker outputs are wrapped as untrusted data too.
- **OpenWebUI backend:** OpenWebUI on port `9891` is a private backend of the bridge. `/webapp/9891/*` answers `403 openwebui_private`, the WebUI has no link to it, and the bridge replaces the bootstrap admin password on first use, keeps the new one in a `0600` file in its state directory and switches sign-up off.
- **Storage:** Secrets are kept in `/etc/tiiny-bridge/secrets.env` (mode `0600`) instead of the init script. Bridge state and crash records are written atomically into a `0700` state directory, never to `/tmp`, and crash records do not contain the panic value.
- **Network:** Web fetches and webhooks pin the checked IP address when connecting and check every redirect. Loopback, private, link-local and CGNAT addresses and the OpenWebUI port are refused, and the HuggingFace and search clients refuse redirects to other hosts.
- **Network:** HuggingFace repository names are validated as `owner/name` before they are placed in a request URL.
- **Network:** The TiinyOS discovery relay handles at most eight packets at a time.
- **Logs:** Tokens no longer appear in log output, the log buffer, the DynDNS status on `/health` or Telegram messages.
- **Telegram bot:** `/use_device` accepts only an IP address from a private, link-local or CGNAT range, so the device token cannot be sent to an arbitrary host.
- **Telegram bot:** `/login`, `/dyndns` and `/wifi_connect` delete the message that carried the secret and say whether the deletion worked; `/client_config` and `/wg_peer` hide secrets.
- **Telegram bot:** Destructive commands are recognised whatever their spacing, and a confirmation can be pressed only by the user who asked for the action.
- **WebUI:** The Content-Security-Policy allows only the page's own scripts (by hash); inline event handlers are gone, and `object-src` and `base-uri` are closed.
- **WebUI:** Server-supplied values are escaped before they are placed into the page (model cards, Vault file names, web app rows, device scan results).
- **WebUI:** The kiosk view uses only a kiosk token typed into that view (kept for the browser tab) and sends only GET and HEAD requests.
- **WireGuard:** Peer and server fields are validated before they reach `uci`.
- **Device link:** The TiinyOS compatibility relays (virtual hosts and the upgrade port `5555`) add the bridge's device token to a request without a credential only when it comes from the TiinyOS desktop: a TiinyOS Host name (`api.tiiny`, `*.api.tiiny`, `*.tiiny.local`) or the listener's own IP, no `Origin` and no cross-site `Sec-Fetch-Site`, and a canonical path (no empty, `.` or `..` segment, no backslash) that is not a device system path. A session the desktop sends itself is passed on unchanged.
- **Device link:** The TiinyOS compatibility listeners close idle connections after 120 s, accept headers up to 16 KiB, share one cap of 32 open connections (about 3.2 MB in the worst case; the oldest idle keep-alive connection makes room for a new client) and keep at most 8 WebSocket tunnels per relay; a further tunnel gets `503 tiinyos_tunnels_busy`.
- **Network:** SSRF-checked fetches (`web_fetch`, web tools, agent `http_request`, webhooks) also refuse the router's own addresses, such as its public WAN and global IPv6 addresses, and LAN hosts on its global IPv6 prefix; a refusal no longer names the internal address the host resolved to (it goes to the debug log only).
- **Access control:** The kiosk token (`BRIDGE_KIOSK_TOKEN`) reads only the exact paths in the `SPEC.md` kiosk column. Sub-paths such as the native importer, model sub-paths, pending Telegram approvals, the log level, the log stream and the diagnostic report (which holds the audit trail) answer `403 kiosk_read_only`.
- **Automation:** `GET /router/webhooks` shows a user name or password in a webhook URL as `xxxxx`; the saved file keeps the full URL for delivery.
- **Local mode (Claude Code):** The local file tools (MCP `local_*`, the local-mode hook) deny `.git`, `.ssh`, `.gnupg`, `.env`, key and credential files in any letter case, so `.GIT/config` can no longer be read on case-insensitive filesystems.
- **OpenWebUI backend:** The sign-up lockdown reads the current OpenWebUI admin config, turns sign-ups off in it and sends the whole object back; a refused lockdown is logged, audited and shown as `openwebui_locked: false` on `/health`.
- **Telegram bot:** `/wg_peer` no longer sends a WireGuard private key to the chat: it needs the device's own public key (`/wg_peer [name] <client_pubkey>`) and returns a config with a placeholder key and no QR code. Without the key it explains how to make one and adds no peer.
- **Telegram Serverless:** Users in `allowed_users` with the default role `user` may run only the user commands the Go bot allows everyone. Admin commands, `/setup`, the Logs and Benchmark buttons, confirmations, Mini App approvals and model commands need an admin (an ID in `ALLOWED_USER_IDS` or role `admin`), and admin commands, `/setup`, agent models (`tiiny-agent`, `tiiny-agent:<name>`) and `/research` work only in the admin's private chat, because the bridge sees tgcloud's admin token.
- **Telegram Serverless:** Dangerous commands ask for confirmation whatever their letter case, `@bot` suffix or spacing, as the bridge normalises them. `/setup` says whether Telegram really deleted the message with the bridge token and advises rotating the token if not; a refused command that carries a secret (`/setup`, `/login`, `/dyndns`, `/wifi_connect`) is deleted too.

## [0.2.0] - 2026-12-07

### Added
- UPX-compressed MIPS release binaries (`tiiny-bridge-linux-mips-upx` shrinking `6.88 MB` → `1.56 MiB` and `tiiny-bridge-linux-mipsle-upx`) and automated GitHub Release publishing on `v*` tags in [ci.yml](.github/workflows/ci.yml).
- Automated stripped OpenWrt 22.03.5 (`ath79/generic`) ImageBuilder script for TP-Link TL-WR1043ND v1 in [build-openwrt-wr1043nd-v1.sh](go-bridge/build-openwrt-wr1043nd-v1.sh).
- Dual-link transport manager (`--device-ip` USB primary + `--wifi-ip` Wi-Fi failover/alternative) in [watchdog.go](go-bridge/watchdog.go) with live `active_transport`, `usb_reachable`, and `wifi_reachable` reporting on `/health`.
- Model Pinning Watchdog (`--pinned-model`, `--pin-interval`, `--pin-force-reload`) in [watchdog.go](go-bridge/watchdog.go) to keep a target model loaded on Tiiny and automatically recover via `start` (or `unload_all` followed by `start`) if unloaded.
- Zero-dependency built-in Telegram Bot (`--tg-token`, `--tg-allowed-users`, `--tg-model`) in [telegram.go](go-bridge/telegram.go) supporting `/status`, `/models`, `/load`, `/unload`, `/interrupt`, `/web`, `/ask`, and direct chat with strict numeric user ID allowlisting.
- Built-in internet browsing for Tiiny models in [webtools.go](go-bridge/webtools.go): `--web-tools` (`TIINY_WEB_TOOLS=true`) injects `web_search` (DuckDuckGo Lite) and `web_fetch` tools into `/v1/chat/completions` when no client tools are provided, plus `/web <query>` in Telegram.
- Transparent `529` (`Retry-After`) retry during model loading, `X-Tiiny-Model-Instance` header forwarding, zero-buffer streaming for `/v1/files` and `/manage/vault/*`, and `/manage/vault/*` (`kb.tiiny.local`) + `/manage/connector/*` (`connector.api.tiiny`) routing in [main.go](go-bridge/main.go).
- Tailscale support: `--tailscale-only` (`BRIDGE_TAILSCALE_ONLY=true`) auto-binding to `tailscale0` IPv4, `tailscale_ip` reporting in `/health`, and OpenWrt setup guide in [tailscale-setup.md](go-bridge/tailscale-setup.md).
- Token usage tracking (`/stats` endpoint and Telegram `/usage` command) and context/output guardrails (`--max-output-tokens`, `--max-context-chars`) in [tokens.go](go-bridge/tokens.go) to prevent over-context `HTTP 500` errors.
- Reusable agent skills in `skills/`: [agile-clean-code](skills/agile-clean-code/SKILL.md), [tiiny-bridge-ops](skills/tiiny-bridge-ops/SKILL.md), [tiiny-token-budget](skills/tiiny-token-budget/SKILL.md), and [tiiny-client-setup](skills/tiiny-client-setup/SKILL.md).
- Mandatory Agile Clean Code / anti-spaghetti directive and repository-level coding-agent token-efficiency rules in [AGENTS.md](AGENTS.md).
- Added `--model-map` (`TIINY_MODEL_MAP`) and `--default-model` (`TIINY_DEFAULT_MODEL`) model rewriting in [main.go](go-bridge/main.go) and [tokens.go](go-bridge/tokens.go).
- Added Go unit tests in [main_test.go](go-bridge/main_test.go) and GitHub Actions CI workflow in [ci.yml](.github/workflows/ci.yml) (`go test` + `amd64`/`arm64`/`mips` builds).
- Added stripped OpenWrt 22.03.5 (`ath79/generic`) guide for TP-Link TL-WR1043ND v1 (`GOARCH=mips GOMIPS=softfloat`) in [wr1043nd-v1-openwrt-22.03.5.md](go-bridge/wr1043nd-v1-openwrt-22.03.5.md).
- Implemented Telegram webhook mode (`--tg-mode webhook`, `--tg-webhook-secret`, `POST /telegram/webhook` with `X-Telegram-Bot-Api-Secret-Token` verification) in [telegram.go](go-bridge/telegram.go) and [main.go](go-bridge/main.go).
- Implemented detached async Telegram result delivery (`X-Tiiny-Telegram-Chat-ID` returning `202 Accepted` and pushing completions via `sendMessage`) in [telegram_async.go](go-bridge/telegram_async.go).
- Added Telegram Serverless (`tgcloud`) scaffold in [tgcloud-bot/](tgcloud-bot/README.md) (`schema.js`, `lib/bridge.js`, `handlers/message.js`, `endpoints/{status,ask}.js`) with mandatory default-deny user whitelisting.
- Added unit tests `TestVerifyWebhookSecret`, `TestTelegramWebhookSecurity`, and `TestAsyncTelegramWhitelist` in [main_test.go](go-bridge/main_test.go), plus `TELEGRAM_MODE` and `TELEGRAM_WEBHOOK_SECRET` in [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt).

### Changed
- Translated all documentation (`SPEC.md`, `dumb-ap-router-setup.md`, `wireguard-setup.md`, `tailscale-setup.md`) and OpenWrt service comments to English.
- Expanded [AGENTS.md](AGENTS.md) and all three skills in `skills/` with explicit step-by-step playbooks, repository maps, architecture invariants, and copy-pasteable verification commands for coding LLMs.
- Secondary no-DHCP OpenWrt router setup guide in [dumb-ap-router-setup.md](go-bridge/dumb-ap-router-setup.md) (static LAN IP, `dnsmasq` disabled, `usb0` with `defaultroute '0'`).
- Full project specification in [SPEC.md](SPEC.md) covering protocol gaps, stripped-down OpenWrt profile, dual USB/Wi-Fi routing, WireGuard, Telegram Bot, and Model Watchdog.
- Updated [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt) to support `LISTEN_ADDR`, `TIINY_WIFI_IP`, `TIINY_PINNED_MODEL`, `TIINY_PIN_FORCE_RELOAD`, and `TELEGRAM_*` configuration variables.
- Updated [main.go](go-bridge/main.go) to route inference and control-plane requests through `activeDeviceURL()` and start the background monitor/watchdog loop.

## [0.1.0] - 2026-12-07

### Added
- Historical zero-dependency Python 3 prototype (`bridge.py`, since removed), Codex CLI configuration ([codex-config.example.toml](codex-config.example.toml)), and live verification script ([test_bridge.sh](test_bridge.sh)).
- Zero-dependency Go bridge ([go-bridge/main.go](go-bridge/main.go), [go-bridge/go.mod](go-bridge/go.mod)) with `/v1/models` schema normalization, OpenAI error normalization, `/v1/responses` to `/v1/chat/completions` translation (non-streaming and SSE), and multi-protocol routing (`/v1/*`, `/anthropic/*`, `/ollama/*`).
- Tiiny device control-plane routing (`/api/v1/*`, `/manage/auth/*`, `/manage/wifi/*`, `/device.json`, `/health`) with automatic virtual `Host:` header injection via `--device-ip`.
- Service definitions and VPN documentation: [tiiny-bridge.service](go-bridge/tiiny-bridge.service), [tiiny-bridge.openwrt](go-bridge/tiiny-bridge.openwrt), and [wireguard-setup.md](go-bridge/wireguard-setup.md).

[Unreleased]: https://github.com/4r04x4t/tiinybridgedevice/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/4r04x4t/tiinybridgedevice/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/4r04x4t/tiinybridgedevice/releases/tag/v0.1.0

