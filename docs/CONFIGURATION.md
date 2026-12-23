# Configuration reference

`tiiny-bridge` accepts configuration by command-line flag or the matching environment variable. A flag value wins over the environment value. Secrets should remain in the bridge `secrets.env` file or the process environment, never in repository files.

The WebUI does not save every setting: the kiosk token (`BRIDGE_KIOSK_TOKEN`) and the cloud keys (`CLOUD_OPENAI_API_KEY`, `CLOUD_ANTHROPIC_API_KEY`) go into `/etc/tiiny-bridge/secrets.env`, and `TIINY_LANG`, `BRIDGE_LOG_LEVEL`, `TIINY_CLOUD_DAILY_TOKEN_BUDGET`, `TIINY_CLOUD_PRICE_PER_M`, `TIINY_VISION_MODEL`, `TIINY_FALLBACK_CHAIN` and `TIINY_MODEL_MAP` into their `KEY="value"` lines in `/etc/init.d/tiiny-bridge`, set over SSH and followed by `/etc/init.d/tiiny-bridge restart` (a configuration import also restores the last two, see [Configuration backup and restore](#configuration-backup-and-restore)).

| Flag | Environment | Default | Purpose |
|---|---|---:|---|
| `--listen` | `BRIDGE_LISTEN` | `127.0.0.1:11435` | HTTP listen address. A non-loopback address requires `BRIDGE_AUTH_TOKEN`; otherwise the bridge refuses to start. |
| none | `TIINY_INSECURE_NO_AUTH` | unset | Set to `true` to allow a non-loopback listen address without a bridge token. For isolated test networks only. |
| none | `TIINY_STATE_DIR` | `/etc/tiiny-bridge/state` | Private state directory (mode 0700). When set, the `--tls-auto` certificate and key are kept there too, else in `/etc/tiiny-bridge`. The `tiiny-bridge-local` Linux installer sets it under `~/.local/state/tiiny-bridge`, so a user service needs no root access. |
| `--local-domain` | `BRIDGE_LOCAL_DOMAIN` | `tiiny-bridge.local` | Local domain reported by the bridge. |
| `--lang` | `TIINY_LANG` | `en` | Default language for WebUI and Telegram texts; an unknown value falls back to `en`. See [TRANSLATING.md](TRANSLATING.md). |
| `--offline` | `BRIDGE_OFFLINE` | `false` | Disable outbound Telegram polling and web tools. |
| `--lan-passthrough` | `BRIDGE_LAN_PASSTHROUGH` | `false` | Enable transparent L7 passthrough. |
| `--tailscale-only` | `BRIDGE_TAILSCALE_ONLY` | `false` | Bind the listening port to the `tailscale0` IPv4 address. |
| `--device-ip` | `TIINY_DEVICE_IP` | unset | Primary Tiiny USB/network address. |
| `--wifi-ip` | `TIINY_WIFI_IP` | unset | Secondary Tiiny Wi-Fi address. |
| `--openai-upstream` | `TIINY_OPENAI_UPSTREAM` | `http://openai.api.tiiny/v1` | Local OpenAI-compatible upstream. |
| `--anthropic-upstream` | `TIINY_ANTHROPIC_UPSTREAM` | `http://anthropic.api.tiiny` | Local Anthropic upstream. |
| `--ollama-upstream` | `TIINY_OLLAMA_UPSTREAM` | `http://ollama.api.tiiny` | Local Ollama upstream. |
| `--cloud-openai-upstream` | `TIINY_CLOUD_OPENAI_UPSTREAM` | `https://api.openai.com` | Cloud OpenAI-compatible base URL. |
| `--cloud-anthropic-upstream` | `TIINY_CLOUD_ANTHROPIC_UPSTREAM` | `https://api.anthropic.com` | Cloud Anthropic base URL. |
| `--cloud-openai-api-key` | `CLOUD_OPENAI_API_KEY` | unset | OpenAI cloud credential held by the bridge. |
| `--cloud-anthropic-api-key` | `CLOUD_ANTHROPIC_API_KEY` | unset | Anthropic cloud credential held by the bridge. |
| `--ollama-port` | `TIINY_OLLAMA_PORT` | `9891` | Private OpenWebUI/Ollama backend port. |
| `--ollama-max-model-gb` | — | `30` | Maximum GGUF model size accepted by preflight. |
| `--openwebui-email` | `OPENWEBUI_EMAIL` | unset | Persisted OpenWebUI account email (secrets.env). The WebUI (System, OpenWebUI account) or `POST /router/openwebui-account` saves it and applies it without a restart. |
| `--openwebui-password` | `OPENWEBUI_PASSWORD` | unset | Persisted OpenWebUI account password (secrets.env). The WebUI (System, OpenWebUI account) or `POST /router/openwebui-account` saves it and applies it without a restart. |
| `--openwebui-bootstrap-email` | `OPENWEBUI_BOOTSTRAP_EMAIL` | unset | One-time OpenWebUI bootstrap email. |
| `--openwebui-bootstrap-password` | `OPENWEBUI_BOOTSTRAP_PASSWORD` | unset | One-time OpenWebUI bootstrap password. |
| `--allow-private-urls` | — | `false` | Permit private pull URLs; disabled by default for SSRF protection. |
| `--compute-plan` | `TIINY_COMPUTE_PLAN` | unset | NPU/CPU model placement plan. |
| `--tiiny-key` | `TIINY_API_KEY` | unset | Optional Tiiny API key. |
| `--tiiny-password` | `TIINY_PASSWORD` | unset | Tiiny password used for bridge-owned token refresh. |
| `--bridge-token` | `BRIDGE_AUTH_TOKEN` | unset | Bearer token required from remote bridge clients. |
| `--client-tokens` | `BRIDGE_CLIENT_TOKENS` | unset | Named client token scopes and quotas. |
| `--kiosk-token` | `BRIDGE_KIOSK_TOKEN` | unset | Read-only kiosk credential. |
| `--responses-mode` | `TIINY_RESPONSES_MODE` | `translate` | Responses API mode: `translate` or `passthrough`. |
| `--pinned-model` | `TIINY_PINNED_MODEL` | unset | Model retained by the watchdog. |
| `--pin-interval` | — | `30` | Watchdog interval in seconds (device probe, discovery and the agent scheduler tick). |
| `--pin-force-reload` | `TIINY_PIN_FORCE_RELOAD` | `false` | Force `unload_all` then `start` after a failed pinned start. |
| `--web-tools` | `TIINY_WEB_TOOLS` | `false` | Inject bridge-owned `web_search` and `web_fetch` tools. |
| `--agent-scheduler` | `TIINY_AGENT_SCHEDULER` | `false` | Run the `schedule:*` and `event:*` triggers of agents. Off by default because every scheduled run takes the single inference slot. `POST /router/settings` with `agent_scheduler` switches it at run time and saves it; the WebUI has no field for it yet. An init script from before this setting does not forward it, so the save answers `persisted: false` until `/etc/init.d/tiiny-bridge` is replaced. |
| `--audit-persist` | `TIINY_AUDIT_PERSIST` | `false` | Also save the admin audit records (admin changes, auth lockouts, Telegram admin commands, MCP state tools) to `/etc/tiiny-bridge/state/audit.jsonl` (mode 0600), so they survive a restart. `1`, `true`, `yes` or `on` turn it on. Writes are batched: at most one every 2 minutes and 30 an hour, plus one final write when the bridge stops (also the restart after a settings save), so the last change is kept; the file is rotated at 16 KiB into `audit.jsonl.1`, so it takes at most 32 KiB of flash. Denials stay in RAM. Off, the trail is RAM-only and still goes to syslog as `[audit]` lines. A factory reset, `sysupgrade -n` or a TP-Link flash erases the file. Set it in the init script; the WebUI does not save it. |
| `--ext-mcp` | `TIINY_EXT_MCP` | `off` | External MCP servers re-exported on `/mcp` as `ext_<server>__<tool>` tools: `off`, `lan` (only `network=lan` servers on a literal RFC1918 or ULA address), `public` (only `https` public servers) or `all` (`1` is an alias). With `off` the registry file is not read, `/router/ext-mcp` answers 404 and no `ext_` tool exists. Any other value stops the start, and so does any value other than `off` without `BRIDGE_AUTH_TOKEN` (in open mode every `/mcp` caller would be an admin). Set it in the init script or the systemd environment file; the WebUI and Telegram do not save it. See [mcp-setup.md](../go-bridge/mcp-setup.md#external-mcp-servers). |
| `--schedule-utc-offset` | `TIINY_SCHEDULE_UTC_OFFSET` | `+00:00` | Fixed UTC offset (`+HH:MM` or `-HH:MM`, at most 14 hours) for `schedule:daily:HH:MM` times. The router has no time zone data, so daylight saving time is not followed; change the offset by hand. A bad value stops the bridge at start. |
| `--max-output-tokens` | `TIINY_MAX_OUTPUT_TOKENS` | `0` | Output-token cap; `0` is unlimited. |
| `--max-context-chars` | `TIINY_MAX_CONTEXT_CHARS` | `0` | Context character budget; `0` disables trimming. |
| `--max-body-bytes` | `TIINY_MAX_BODY_BYTES` | `4194304` (4 MiB) | Largest request body in bytes on every route except the streamed uploads (`/v1/files`, `/v1/audio/transcriptions`, `/v1/audio/translations`, `/manage/vault/`, firmware uploads), which keep their own limits. A larger body is refused with `413` (`request_too_large`; Anthropic error shape on `/anthropic/*`); a body whose `Content-Length` is already larger is refused at once, before it waits for the body budget or the inference slot. Exceptions: in route mode `cloud`, a body the bridge streams to the cloud unread (`/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/v1/responses`, `/v1/embeddings`) is not held in memory, so a cap below 4 MiB does not apply to it and it keeps 4 MiB; the OpenAI chat and completions cloud routes read their body to ask for stream usage and keep the configured cap. `/mcp` answers a JSON-RPC error with `400` to a chunked body over the cap (a declared `Content-Length` over the cap gets `413`). `0`, a negative value or an invalid environment value means the default; the `/anthropic/v1/messages` routes never read more than 4 MiB. The same value bounds the bodies that `/anthropic/v1/messages` and `/anthropic/v1/messages/count_tokens` requests hold at once (they share one budget, so `count_tokens` calls can make a `/v1/messages` request wait): a request that does not fit waits unread until earlier ones have answered. A body without a `Content-Length` (chunked) reserves the whole budget. `claude-*` requests that the bridge sends on to the cloud share this budget too, until the cloud has received the request. `/v1/responses` (translate mode) and `/v1/chat/completions` with `--web-tools` wait for the inference slot before they read their body. The OpenWrt init script sets `1048576` (1 MiB): the router holds an inference body several times over while it is decoded and forwarded, and about 1 MiB is what its free memory allows. |
| `--max-json-values` | `TIINY_MAX_JSON_VALUES` | `0` (body cap / 16: `262144` at 4 MiB, `65536` at the router's 1 MiB) | Most JSON values (arrays, strings, numbers, booleans and nulls count 1, an object counts 4, object keys do not count) that a request body may hold before the bridge decodes it. Decoding into Go maps costs far more memory than the body: on the 32-bit router, 1 MiB of empty messages grows to about 13.5 MiB, and a decoded object costs several times as much as any other value, hence its weight; at the router's limit no body decodes to more than about 3 MiB plus its own size. The limit holds per request. The bridge counts the values in one pass over the body it has already read, without allocating, and answers a body over the limit with `413` (`request_too_large`; Anthropic error shape on `/anthropic/*`) before it decodes or forwards it. Checked on the inference proxy (`/v1/chat/completions` and the other inference paths), `/v1/responses` in translate mode, `/v1/chat/completions` with `--web-tools`, `tiiny-agent:*` chats, `/anthropic/v1/messages`, detached Telegram jobs (`X-Tiiny-Telegram-Chat-ID`), `/mcp` and the admin route `/router/hf/ollama/chat`. `0`, a negative value or an invalid environment value means the derived default; there is no "off" value, set a large number instead. A long chat of ordinary turns stays far below the limit (4,000 turns of 200 characters count about 24,000). The inference paths include `/v1/embeddings`: input sent as token ids counts one value per token, so on the router an embeddings batch of more than about 65,000 token ids in total is refused with `413` although its body (about 400 KB) is far below the body cap; send text input or split the batch. |
| `--model-map` | `TIINY_MODEL_MAP` | unset | Comma-separated model rewrite map. |
| `--default-model` | `TIINY_DEFAULT_MODEL` | unset | Model used when a request omits one. |
| `--helper-model` | `TIINY_HELPER_MODEL` | unset | Fast helper model. |
| `--vision-model` | `TIINY_VISION_MODEL` | unset | Vision model for `tiiny-auto`. |
| `--fallback-chain` | `TIINY_FALLBACK_CHAIN` | unset | `model-a>model-b` degraded fallback chain. |
| `--mock-model` | `TIINY_MOCK_MODEL` | `false` | Enable deterministic offline `tiiny-mock` responses. |
| `--timeout` | — | `240` | Upstream response-header timeout in seconds. |
| `--hf-timeout` | `TIINY_HF_TIMEOUT` | `900` | Response-header timeout in seconds for hf.co/ models (the Tiiny's OpenWebUI/Ollama, CPU only). Loading a model into RAM takes minutes, so these requests get their own, longer limit; when it runs out the reply is 504 `model_loading_timeout`. See [hf-models-openwebui.md](hf-models-openwebui.md). |
| `--hf-make-room` | `TIINY_HF_MAKE_ROOM` | `ollama` | What the bridge frees when Ollama refuses an hf.co/ model for lack of RAM, before it retries the request once: `off` (nothing; 507 `model_too_large_for_memory`), `ollama` (unload other loaded Ollama models, the one expiring first first), `all` (also stop the running NPU models, the pinned one included, and every web app except OpenWebUI and its Ollama). Saved by `POST /router/settings` (`hf_make_room`) and the WebUI. See [hf-models-openwebui.md](hf-models-openwebui.md). |
| `--tls-cert` | `BRIDGE_TLS_CERT` | unset | TLS certificate path. |
| `--tls-key` | `BRIDGE_TLS_KEY` | unset | TLS private-key path. |
| `--tls-auto` | `BRIDGE_TLS_AUTO` | `false` | Generate a self-signed certificate automatically. |
| `--dyndns-provider` | `DYNDNS_PROVIDER` | unset | `duckdns` or `dynv6`. |
| `--dyndns-domain` | `DYNDNS_DOMAIN` | unset | DynDNS hostname. |
| `--dyndns-token` | `DYNDNS_TOKEN` | unset | DynDNS update token. |
| `--dyndns-interval` | — | `5` | DynDNS update interval in minutes. |
| `--idle-unload-minutes` | `TIINY_IDLE_UNLOAD_MINUTES` | `15` | Idle model unload interval; `0` disables it. |
| `--tg-token` | `TELEGRAM_BOT_TOKEN` | unset | Telegram bot token. |
| `--tg-allowed-users` | `TELEGRAM_ALLOWED_USERS` | unset | Default-deny numeric Telegram user allowlist. |
| `--tg-admin-users` | `TELEGRAM_ADMIN_USERS` | unset | The allowed users who may run admin commands (everything except chat, help, status, models and the other user-level commands). Admin commands are accepted only in the admin's private chat with the bot. Unset: every allowed user is an admin. |
| `--tg-model` | `TELEGRAM_MODEL` | unset | Default Telegram model. |
| `--tg-mode` | `TELEGRAM_MODE` | `polling` | Telegram mode: `polling` or `webhook`. |
| `--tg-webhook-secret` | `TELEGRAM_WEBHOOK_SECRET` | unset | Telegram webhook verification secret. |
| `--tiinyos-compat` | `TIINYOS_COMPAT` | `false` | Enable TiinyOS relay listeners. Their TCP listeners share one cap of 32 open connections (about 3.2 MB worst case); when they are all in use, the oldest idle keep-alive connection is closed for a new client, and only busy connections make it wait. |
| `--tiinyos-udp-addr` | `TIINYOS_UDP_ADDR` | `0.0.0.0:39217` | TiinyOS discovery UDP address. |
| `--tiinyos-discovery-addr` | `TIINYOS_DISCOVERY_ADDR` | `127.0.0.1:39218` | TiinyOS `device.json` TCP address. |
| `--tiinyos-http-addr` | `TIINYOS_HTTP_ADDR` | `127.0.0.1:80` | TiinyOS virtual-host/WebSocket relay address. The relay adds the bridge's device token to a request without a credential only when its `Host` is a TiinyOS name (`api.tiiny`, `*.api.tiiny`, `*.tiiny.local`) or this listener's own IP, it carries no `Origin` and no cross-site `Sec-Fetch-Site`, and the path is canonical (no empty, `.` or `..` segment, no backslash) and not a device system path (`/api/v1/sys/*`). |
| `--tiinyos-upgrade-addr` | `TIINYOS_UPGRADE_ADDR` | `127.0.0.1:5555` | TiinyOS firmware relay address. The bridge adds its device token here under the same rule as on `--tiinyos-http-addr`; a session the desktop client sends itself is passed on unchanged. |
| `--mcp-stdio` | — | `false` | Run the MCP server over stdio. |
| `--mcp-url` | `TIINY_MCP_URL` | unset | Remote bridge URL used by MCP stdio mode. |
| `--cli` | — | `false` | Run the remote CLI client. |
| `--url` | `TIINY_BRIDGE_URL` | `http://127.0.0.1:11435` | Remote CLI bridge URL. |
| `--token` | `BRIDGE_AUTH_TOKEN` | unset | Remote CLI bearer token. |
| `--token-file` | — | unset | File containing the remote CLI bearer token. |
| `--version` | — | `false` | Print version and repository URL. |
| `--log-level` | `BRIDGE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. |
| `--log-lines` | — | `250` | Maximum in-memory log lines. |
| `--debug` | — | `false` | Enable request/latency debug logs. |
| — | `ANTHROPIC_UPSTREAM_API_KEY` | unset | Alternative Anthropic cloud key loaded from bridge secrets. |
| — | `TIINY_ANTHROPIC_CLOUD_URL` | `--cloud-anthropic-upstream` | Legacy Anthropic cloud URL override for the hybrid path. |
| — | `TIINY_CLOUD_DAILY_TOKEN_BUDGET` | unset | Daily cloud-token ceiling. |
| — | `TIINY_CLOUD_PRICE_PER_M` | `15` | Estimated USD per million cloud tokens used by savings reporting. |
| — | `TIINY_LOCAL_MODE` | unset | `1` enables the local PC hook mode. |
| — | `TIINY_LOCAL_ON_FAIL` | unset | Hook failure policy: `block` or `cloud`. |
| — | `TIINY_LOCAL_MODEL` | unset | Preferred model for local hook sessions. |
| — | `TIINY_LOCAL_PRESET` | unset | Preferred preset for local hook sessions. |
| — | `TIINY_MCP_ROOT` | unset | Root directory of the read-only `local_*` MCP file tools. With `--mcp-stdio` it defaults to the working directory. On the HTTP server (`POST /mcp`) and in agent runs the file tools are refused until it is set explicitly; `/` is never accepted. |
| — | `CLAUDE_BIN` | `claude` | Executable used by `claude-tiiny`. |

## Configuration backup and restore

`GET /router/config/export` downloads the settings and the agent definitions as JSON (secrets only as `*_set` flags). `POST /router/config/import` takes that file and saves its settings the same way as `POST /router/settings`: the runtime values change at once and `TIINY_DEFAULT_MODEL`, `TIINY_HELPER_MODEL`, `TIINY_MODEL_MAP`, `TIINY_FALLBACK_CHAIN`, `TIINY_PINNED_MODEL` (an empty value clears the pin), `TIINY_MAX_OUTPUT_TOKENS`, `TIINY_MAX_CONTEXT_CHARS`, `TIINY_IDLE_UNLOAD_MINUTES`, `TIINY_WEB_TOOLS` and `BRIDGE_OFFLINE` are written to `/etc/init.d/tiiny-bridge`; agents go to `agents.json` in the private state directory. The reply is `{"imported":true,"persisted":...,"persist_note":"...","skipped":[...]}`: `persisted` is `false` with a note when the init script could not be written or does not forward a key, and `skipped` lists the deployment addresses found in the file (`listen`, `local_domain`, `device_ip`, `wifi_ip`), which are never applied. An invalid model ID or bad JSON is refused with `400` before anything changes.

## Saved token counters

The bridge keeps its token counters across restarts in `token-stats.json` in its private state directory (`/etc/tiiny-bridge/state`, mode `0600`). The file holds the totals shown by `/stats`, the per-client usage (the largest clients first, at most 256), today's cloud counters with the "80% / 100% budget alert already sent" flags, the daily windows of `--client-tokens` `tpd=` quotas, and the usage history served by `GET /stats/history` (48 hourly and 35 daily buckets). It stays under 16 KB.

- It is written at most once an hour, only when something changed, and on a graceful stop (`SIGTERM`, `SIGINT`), so the router's flash sees about 24 small writes a day. A crash or power cut loses at most the last hour.
- Nothing is saved while the system clock is still before 2025 (a router without a battery clock starts in 1970 until NTP or the device sets it). Until then the day is not changed either: the restored cloud counters and alert flags stay, usage still counts toward them, and the usage history skips that time.
- At start a missing, unreadable, oversized or wrong-version file is ignored with one log line, and the bridge starts from zero. When the UTC day changed while the bridge was down, the daily cloud counters and alert flags are reset, as a live day change does.
- Delete the file while the bridge is stopped to reset every counter.

## Saved admin state

Some admin-defined stores are kept in the private state directory `/etc/tiiny-bridge/state` (mode `0700`, files `0600`, written atomically on every change) and read back once at start. A file that is missing, unreadable, larger than its cap or of another `version` is ignored with one log line and the built-in set is used. Entries the API would refuse are dropped on load with a log line, so a hand-edited file cannot bypass the API rules or caps. The router has little free flash, so each file also has a small total cap: a change that would make an entry or the whole file larger than its cap is refused with `507` (`preset_storage_full`, `webhook_storage_full`) and changes neither the store nor the file; deleting entries always fits.

| File | Route | Cap | Load rules |
|---|---|---:|---|
| `presets.json` | `/router/presets` | 32 presets, 32 KiB each, 128 KiB per file | Name must be non-empty after trimming; a duplicate name keeps the first entry. A saved file replaces the built-in presets, so a deleted built-in stays deleted. |
| `webhooks.json` | `/router/webhooks` | 16 webhooks, 16 KiB each, 64 KiB per file | URL (surrounding spaces trimmed, as on `POST`) must pass the same http/https and SSRF checks as the API under the running `--allow-private-urls` setting; a missing id gets a new one; a duplicate id keeps the first entry. The file holds the full URLs (including any credentials in them), which is why it is `0600`; log lines name only the entry index and reason, and `GET /router/webhooks` shows any user-info part of a URL as `xxxxx`. |
