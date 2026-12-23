# Upgrade Notes

Behaviour that changed on purpose in the unreleased version. Read this before replacing a running bridge; each entry says what you may have to do.

## Routing

### Callers without a client token have fixed names
Route modes are stored per client name. A request with the admin bridge token is named `admin` unless it sends `X-Tiiny-Client`; the CLI sends `cli`, the WebUI `webui` and the Telegram bot `telegram`. With no tokens configured at all, the header is honoured as well and a caller without it is named `local`. These names are always listed by `GET /router/route` and in the WebUI Routing panel. A client token cannot choose a name through the header.

- **Do this:** to let the WebUI, the CLI or a bridge without tokens reach the cloud, or use web tools in agents, set the route of that name, for example `tiiny-bridge --cli route cli auto`. A route stored earlier for an `anonymous-...` name no longer applies to these callers.

### `claude-*` models need `auto` or `cloud` route mode
Every client starts in `local` route mode, and in that mode nothing is sent to a cloud API. A request for a `claude-*` model on `/anthropic/v1/messages` is therefore refused with `403` (`permission_error`) instead of being forwarded to the Anthropic API. The message names the client whose route has to be changed.

- **If you used the hybrid router before:** set the route of each client that should reach the cloud to `auto` or `cloud`. Use the WebUI Routing panel, `tiiny-bridge --cli route <client> auto`, the Telegram `/route <client> auto` command, or `POST /router/route` with `{"client":"<name>","mode":"auto"}`. The token still needs `cloud=true` and the daily cloud budget still applies.
- **If a tool insists on `claude-*` model names but must stay local:** add a per-client alias, for example `POST /router/route/aliases` with `{"client":"<name>","aliases":{"claude-*":"<local model>"}}`. Aliases now apply on the Anthropic path as well.
- An exact alias wins over a wildcard alias (`gpt-4` is no longer resolved through `gpt-4*`).

### Cloud budget counts more
Streamed cloud responses, Anthropic prompt-cache tokens and streamed OpenAI calls now count against `TIINY_CLOUD_DAILY_TOKEN_BUDGET`. The budget is reached sooner than before for the same traffic.

### `X-Tiiny-Served-By` has one format
The reply header `X-Tiiny-Served-By` is always `local:<model>` or `cloud:<provider>`. Earlier unreleased builds sent a bare model name for `tiiny-auto` requests.

- **If a script reads the header:** compare the part after the colon, or the whole value including the prefix.

## Access control

### Requests without a token
A request without any token still gets `401` but no longer counts toward the per-address throttle. On a bridge without tokens, admin-only MCP tools are available over HTTP, as agent runs already were. The MCP tool `tiiny_health` reports the recorded state, like `/health`.

### Admin routes only from the local network
Requests to `/router/*` (except `/router/about`), to the device's system paths (`/api/v1/sys/...` on every route that forwards to the device, and its firmware upgrade port) and to `unload_all` are answered with `403` (`admin_lan_only`) unless they come from loopback, a private or link-local address, or the `100.64.0.0/10` range that Tailscale uses. No setting turns this off.

- **Do this:** administer the bridge from the LAN or through WireGuard or Tailscale. A port forward from the internet reaches the inference routes only.

### Admin routes need the admin bridge token
With client tokens configured but no `BRIDGE_AUTH_TOKEN`, client tokens used to be accepted on `/router/*`. They are now refused with `401`.

- **Do this:** set `BRIDGE_AUTH_TOKEN` and use it in the WebUI and the CLI.

### Wrong tokens are throttled
After ten failed authentications within five minutes from one address the bridge answers `429` (`auth_throttled`) with a `Retry-After` header and a growing delay. After fifty failures the address is locked out for 15 minutes. Loopback is exempt, and a valid client, kiosk or ephemeral token that is refused on an admin route does not count as a failure.

- **Do this:** correct the token in a misconfigured client instead of letting it retry, and wait for the `Retry-After` time after a lockout.

### `X-Tiiny-Client` needs the admin token
The header that names the client a request is routed and counted as is honoured only on requests that carry the admin bridge token. With a client token the client is the name of that token; without a token it is an anonymous name derived from the address and the user agent.

- **Do this:** give each tool its own entry in `BRIDGE_CLIENT_TOKENS` instead of sending the header.

### The Tiiny login reply has no device keys

`POST /manage/auth/login` no longer returns `auth_key` and `attestation`. **Do this:** a script that read the key from this reply uses `GET /router/token` with the admin token instead.

### `/v1/batch` runs as the caller
The items of a batch are executed with the token that submitted the batch, not with the admin token. The caller's quota, its `cloud` scope and its usage accounting apply to every item.

- **If a batch relied on admin rights:** submit it with a token that has the rights its items need.

### No open bridge on the network
The bridge refuses to start on a non-loopback listen address without `BRIDGE_AUTH_TOKEN`. The shipped systemd unit listens on `127.0.0.1` by default.

- **Do this:** set `BRIDGE_AUTH_TOKEN` before using `BRIDGE_LISTEN=0.0.0.0:11435`. `TIINY_INSECURE_NO_AUTH=true` is the explicit opt-out for an isolated test network.

### Client tokens are limited in MCP and agents
Over HTTP, a client or ephemeral token may only call the read-only MCP tools. The `local_*` file tools and every unknown tool need the admin token. An agent started with a client token cannot use admin-only tools, and tools listed in an agent's `approvals` only run inside a durable job that an admin approved.

### Agents follow the caller's route mode
An agent run started over HTTP (`tiiny-agent:<name>` models, `/a2a/tasks`, MCP `agent_run`, `/router/agents/*`) inherits the strictest network policy of `--offline`, the calling client's route mode and its parent agent. Because every client starts in `local` mode, such runs have no web tools (`web_search`, `web_fetch`, `http_request`) until that client's route is `auto` or `cloud`. Telegram and scheduled jobs are not affected, except Telegram `/research` (next section).

- **Do this:** set the route of the client that runs web-using agents to `auto`.

### Research follows the caller's route mode
`POST /router/research` and Telegram `/research` no longer search DuckDuckGo for a client in `local` route mode, the default for every client including `admin` and `telegram`, or for a request that sends `X-EGRESS: local`. A skipped search shows as `tools_unavailable: [{"tool":"web_search","reason":...}]` on the job, also in the `202` reply. The job's model call now uses the calling client's route instead of always `admin`'s. Telegram `/research` follows the `telegram` client's route mode on every path (the bot, the serverless bot and `POST /router/telegram/command`), whatever the caller's own route mode; only an `X-EGRESS: local` header sent with that request still keeps it off the web.

- **Do this:** to keep web search in research, set the route mode of `admin` (HTTP callers without `X-Tiiny-Client`) or `telegram` to `auto` or `cloud` in the WebUI or with `POST /router/route`.

### Local file tools need an explicit root on the bridge
On the HTTP MCP endpoint and inside agent runs, the `local_*` tools that read files are refused unless `TIINY_MCP_ROOT` names the directory they may read; `/` is never accepted. The stdio MCP server on a PC keeps using its working directory.

### Durable agent jobs
Job ids are random strings, a non-admin token can read only the jobs it created, a job task longer than 8 KiB is rejected, and at most 20 finished jobs are kept. A job found running or queued on disk after a restart is reported as failed. Jobs waiting for approval are bounded too: only the newest 20 keep waiting, none longer than 24 hours; the others become `expired` and can no longer be approved. An admin can name the client that may poll a job with `"client": "<name>"`. Runs report the tools they could not use in `tools_unavailable`. The MCP methods `resources/read` and `prompts/get` need the admin token over HTTP.

### External MCP servers need the admin token
External MCP servers are new and off by default (`TIINY_EXT_MCP=off`): nothing is read and nothing changes until you turn them on. Any other mode (`lan`, `public`, `all`) stops the start when `BRIDGE_AUTH_TOKEN` is not set, because in open mode every `/mcp` caller would be an admin. Their `ext_<server>__<tool>` tools are listed and callable for admin callers only; an agent may use one only when it names it exactly, and a pinned tool not marked `noapprove` runs only inside an admin-approved durable job (a nested `agent_run` does not inherit that approval). One call may take up to 660 s (`--timeout`, default 30 s). The CLI `ext-mcp-add` refuses a token longer than 512 bytes. Audit records of external calls (`ext_mcp_call`) carry the caller's `ip` and `label`, and changes through `/router/ext-mcp` name the server.

- **Do this:** set `BRIDGE_AUTH_TOKEN`, then replace `/etc/init.d/tiiny-bridge` with the shipped `go-bridge/tiiny-bridge.openwrt` before setting `TIINY_EXT_MCP` there; an older init script does not forward it, and the WebUI and Telegram do not save it. On a PC, set it in `/etc/tiiny-bridge.env` for the systemd unit.

### Device system paths are admin-only on every spelling
The device's system API (`/api/v1/sys/...`) and its firmware upgrade port `5555` need the admin token from the local network on every route that forwards to the device, however the path is spelled. Control-plane paths with empty or dot segments are rejected with `400`.

- **Do this:** use the admin token for a web app on the device that has `/api/v1/sys/...` paths of its own; a client token no longer opens them through `/webapp/<port>/`.

### Kiosk token reads exact paths only
`BRIDGE_KIOSK_TOKEN` opens only the exact paths in the `SPEC.md` kiosk column; sub-paths are no longer included. A wall display or script that reads `/router/logs/report`, `/router/logs/stream`, `/router/logs/level`, `/api/v1/models/<id>` or the importer paths with the kiosk token now gets `403 kiosk_read_only`. The WebUI kiosk view (`?kiosk=1`) keeps working.

- **Do this:** use the admin token for those reads.

### Usage routes need a token
`/stats`, `/stats/history` and `/metrics` require a bridge token (admin, client, ephemeral or kiosk) when any token is configured; without one they answer `401`. Bridges with no token configured are unchanged.

- **Do this:** give Prometheus scrapers and scripts that read them an `Authorization: Bearer <token>` header with a client or kiosk token (Prometheus: `authorization: { credentials: <token> }` in the scrape config).

## Device discovery

The bridge no longer switches to a device just because a host answered the LAN discovery broadcast. Only the configured address or the peer of a directly connected USB link is selected automatically.

- **If your Tiiny is reached over the LAN or Wi-Fi:** set `TIINY_DEVICE_IP` or `TIINY_WIFI_IP`, or choose the device once with the WebUI "Scan" list ("Use") or the Telegram `/use_device` command.
- `/health` reports the state recorded by the monitor loop (up to about 20 seconds old) and no longer probes the device itself.

## Telegram bot

- **Language:** replies that were hard-coded in Hungarian are English by default. The bot answers in the sender's Telegram language when a translation exists; set `--lang hu` / `TIINY_LANG=hu` to make Hungarian the default for everyone.
- **Admin commands:** they are accepted only in the admin's private chat with the bot, not in groups. Set `TELEGRAM_ADMIN_USERS` (or the "Admin User IDs" field in the WebUI) to limit admin commands to named users; without it every allowed user remains an admin.
- **Confirmations:** `/hf_del` now asks for confirmation, and a Confirm button only works for the user who requested the action.
- **`/use_device`:** it accepts only a bare IP address from a private, link-local or CGNAT range. A host name, an address with a port, a public address or loopback is refused.
- **`/route`:** a change needs a client name and a mode (`/route <client> <local|cloud|auto> [duration]`), it is an admin command, and every change asks for confirmation. `/route` alone shows the bot's own mode and `/route <client>` shows that client's mode.
- **Roles in what users see:** `/help`, the command menu and the pinned dashboard show non-admins only the user-level commands; the last error line and the Logs button appear only in admin chats. `/model tiiny-agent:<name>` is admin-only. `/about` is open to all users.
- **Long requests:** a handler may run for twice the request timeout (480 seconds by default); after that the user gets a "took too long" message. The same holds for a detached job (`X-Tiiny-Telegram-Chat-ID`), which keeps one of the two job slots for that long.
- **Alerts:** bridge alerts (component health, auth lockouts, cloud budget) go only to the admins' private chats: `TELEGRAM_ADMIN_USERS`, or every allowed user when it is empty. Allowed users who are not admins stop receiving them.
- **Menu:** non-admins no longer see the Logs and Benchmark buttons in `/menu`, and pressing an old Benchmark button answers "admin only".
- **Size limits:** photos above 2 MiB, audio above 8 MiB and forwarded text documents above 128 KiB are refused or cut with a message. Detached Telegram jobs (`X-Tiiny-Telegram-Chat-ID`) are limited to two at a time and a 512 KiB request body.
- **`/wg_peer`:** it needs the device's own WireGuard public key (`/wg_peer [name] <client_pubkey>`) and no longer makes a key pair or a QR code in the chat. Without the key it adds no peer and explains how to make one. **Do this:** run `wg genkey | tee priv | wg pubkey` on the device, or add the device in the WebUI on the LAN.
- **Scheduled runs:** with the agent scheduler on, the admins' private chats get one message each time a scheduled or event agent run ends.
- **Health alerts:** admin chats get a second message when a component incident closes ("Component recovered: ..."). Both health alert texts follow `--lang` / `TIINY_LANG`; the English texts are unchanged.
- **Command API errors:** `POST /router/telegram/command` answers a bad body with an OpenAI-shaped error (`invalid_json`, `missing_text`) instead of `{"error":"text is required"}`. Clients that parse that error text need a change.

### Telegram Serverless (`tgcloud-bot`)
The serverless bot no longer reads the bridge address and token from placeholders in its code. Until both are stored, every bridge call answers with a set-up message.

- **Do this:** before upgrading, give at least one account admin rights: put its numeric ID in `ALLOWED_USER_IDS` in `tgcloud/lib/bridge.js`, or run `UPDATE allowed_users SET role = 'admin' WHERE user_id = <id>;`. Then send `/setup <https-url> <token>` once from that admin account, in a private chat with the bot. The address must be HTTPS; the bot tries to delete the message that carried the token and says whether that worked, and the chat that sent it receives the bridge outage notices.
- **Roles:** a row in `allowed_users` with the default role `user` may now run only the user commands the Go bot allows everyone, in any allowed chat. `/setup`, admin commands, the Logs and Benchmark buttons and confirmations need an admin in a private chat with the bot, and the Mini App approvals and model commands need an admin.
- **Agent models:** agent models (`tiiny-agent`, `tiiny-agent:<name>`) and `/research` need an admin in a private chat: `/model tiiny-agent:...`, `/preset use` of a preset with an agent model, and an agent model in the Mini App `ask` or `settings` endpoint are refused for users. A user whose saved Mini App model is an agent model gets an error from `ask` until the model is changed.
- **Upgrade order:** upgrade the bridge before tgcloud. tgcloud now sends `"sender_admin": false` with users' commands and allows users `/research` and `/preset use` with an agent preset only when the bridge confirms that it honours the field; an older bridge ignores it, and users keep getting refused as before.
- **Running button:** it reads `GET /api/v1/models/running` directly and shows the JSON, because `/running` is an admin command the bridge refuses for a user's relayed command.
- **DEFAULT_MODEL:** an agent model (`tiiny-agent`, `tiiny-agent:<name>`) in `DEFAULT_MODEL` (`tgcloud/lib/bridge.js`) is ignored, with an error in the log. **Do this:** if you set one, change it to an ordinary model or leave it empty.

## WebUI

- **New layout:** seven tabs instead of ten, with the same functions: Overview, Models, Chat (chat, Vault files, agents), Media, Connect (client configuration, Telegram, API tester), Network (Wi-Fi, WireGuard, HTTPS/DynDNS) and System (Tiiny login, bridge settings, router, danger zone). The token field, language and theme are behind the Settings button in the header; it opens by itself after a `401`.
- **Client name:** the page sends `X-Tiiny-Client: webui`. To let the WebUI reach the cloud or give its agents web tools, set the route of `webui` in the Routing panel.
- **Kiosk view (`?kiosk=1`):** it no longer uses a bridge token saved in the normal view. Type the kiosk token (`BRIDGE_KIOSK_TOKEN`) into the kiosk view itself; it is kept only for that browser tab, so it must be entered again after the tab is closed. The page sends only GET and HEAD requests there.
- **Confirmations:** Vault and fallback model delete, Unload All, Clear Logs, router Wi-Fi off and the "Save & Restart" buttons ask before they act.
- **Content-Security-Policy:** inline scripts and inline event handlers are blocked. A browser extension or a custom snippet that injected inline code into the page will stop working.

## Replies

`X-Tiiny-Served-By` and `X-Tiiny-Degraded` are sent only with a model reply, never with an error; on `/anthropic/v1/messages` a local model reply carries `local:<model>` for every model name, not only for `tiiny-auto`. Errors from `/router/agents/*` and `/a2a/tasks` are `{"error":{"message","type","code"}}` instead of `{"error":"text"}`, and a `405` carries an `Allow` header; a script that read the error as a string must read `error.message`. Denying or cancelling an agent job that has already finished answers `409 job_finished`. Errors from `/router/pipelines` have the same shape (a failed step, `502`, still lists the steps that ran in `steps`), as do `409 modeltest_busy` and `400 baseline_not_found` from `/router/modeltest`; `DELETE /router/modeltest/<id>` on a finished run answers `409 modeltest_finished` and keeps its status. On `/v1/responses` (translate mode) an upstream reply above 4 MiB is refused with `502 upstream_response_too_large`. When a structured-output repair call fails, the model's first reply is returned. A JSON schema that needs more than 50,000 validation steps is not validated.

## Request body size

- **Cap:** `--max-body-bytes` / `TIINY_MAX_BODY_BYTES` sets the request body cap: 4 MiB by default and 1 MiB in the shipped OpenWrt init script. A request whose `Content-Length` is over the cap is answered `413 request_too_large` before authentication and before any queue (Anthropic error shape on `/anthropic/*`), so an unauthenticated client sending such a body sees 413, not 401. **Do this:** a client that sends large images or very long histories to the router must stay under 1 MiB or the owner raises `TIINY_MAX_BODY_BYTES` (each extra MiB costs several MiB of router RAM).
- **Cloud routes:** over-cap bodies get `413` instead of `400 cloud_request_body` or `502 cloud_upstream_error`. In route mode `cloud`, bodies the bridge streams to the cloud unread (`/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/v1/responses`, `/v1/embeddings`) keep a 4 MiB cap even where the configured cap is lower.
- **Queue:** with `--web-tools`, `/v1/chat/completions` requests wait in the inference queue before their body is read.
- **JSON value limit:** a body with more than `--max-json-values` / `TIINY_MAX_JSON_VALUES` JSON values (default: body cap / 16, 65,536 on the router; an object counts as 4) is refused with `413 request_too_large`. Ordinary chats stay far below it (4,000 turns count about 24,000). It also applies to `/v1/embeddings`, where input sent as token ids counts one value per token. **Do this:** split embeddings batches of more than about 65,000 token ids on the router, or set `TIINY_MAX_JSON_VALUES` in the init script.
- **count_tokens:** `/anthropic/v1/messages/count_tokens` shares the body budget with `/anthropic/v1/messages`, so many parallel `count_tokens` calls can make a `/v1/messages` request wait (`503 overloaded_error` if its client gives up).
- **Vault subdomain:** requests to `vault.*` / `kb.*` are exempt from `--max-body-bytes` like `/manage/vault/*`, so an oversized request without a token now gets `401` instead of an early `413`. Bridge routes under that Host keep the cap.
- **GC tuning:** the shipped init script sets `GOMEMLIMIT=14MiB` and `GOGC=400` (it was `GOGC=50`). On this router every GC cycle re-reads megabytes of the 10 MB binary from compressed flash, so a frequent GC kept the single core in the kernel and requests took seconds to minutes. **Do this:** a kept `/etc/init.d/tiiny-bridge` from an older build still says `GOGC=50` (or `GOMEMLIMIT=8MiB` from a build of 2026-12-10): set `GOMEMLIMIT=14MiB` and `GOGC=400` there and restart the bridge.

## hf.co model loading (0.3.1)

- hf.co requests wait up to `TIINY_HF_TIMEOUT` (900 s) for the first byte instead of 240 s.
- With `TIINY_HF_MAKE_ROOM` unset (`ollama`), a refused hf.co request now unloads other loaded hf.co models automatically. **Do this:** set it to `off` to keep the old behaviour; `all` also stops NPU models (the pinned one too; its watchdog reloads it) and other web apps.
- **Do this:** replace `/etc/init.d/tiiny-bridge` with the shipped one to set and save these two settings; with an older init script the defaults apply and saving `hf_make_room` as `off` or `all` reports "not saved" (in the WebUI for the whole form: the other fields are stored, but Save and restart does not restart).

## OpenWebUI account

Instead of adding `OPENWEBUI_EMAIL` / `OPENWEBUI_PASSWORD` to `/etc/tiiny-bridge/secrets.env` over ssh, use WebUI → System → OpenWebUI account. Accounts already in secrets.env keep working and show up there; the init script does not need replacing.

## Router build

`tiiny-bridge --cli ...` and the local-mode hook commands are not in the router binary any more; run them from a PC build. A router binary built by hand needs `-gcflags=-l` (main package only, never `all=-l`). HuggingFace search, files and resolve answer `503 router_offline` when the router has no internet (was `502 hf_unreachable`); pulls by exact name still work then, because the Tiiny downloads them.

## Large numbers

A JSON integer above 2147483647 in Anthropic `max_tokens`, agent `max_tokens` / `max_completion_tokens`, MCP `tiiny_chat` / `local_*` `max_tokens` or a model listing's context window is clamped to 2147483647 on every platform. 64-bit builds used to forward the raw value and the router wrapped it. Values within that range are unchanged.

## Credentials sent upstream

Once the bridge has any bridge, client or kiosk token configured, a caller's own `Authorization` / `x-api-key` is never forwarded to the device. If the bridge has no device token or password yet, upstream requests then carry no credential. This also holds for `--lan-passthrough` and `/webapp/<port>/`; the TiinyOS compatibility listeners still pass the desktop client's own session on. They add the bridge's own device token only to a request from the TiinyOS desktop (a TiinyOS Host name or the listener's IP, no cross-site `Origin`) on a canonical path that is not a device system path; any other request, a path with a doubled slash included, reaches the device without it.

- **Do this:** log the bridge in to the device (`TIINY_PASSWORD` or the WebUI login) so it holds its own device token.

## Router administration and model management

- **Wi-Fi off:** `POST /router/wifi` must carry `"enabled": false` together with `"confirm": "WIFI_OFF"`. The WebUI and the Telegram bot send it after their confirmation step; a script of your own must add the field.
- **Settings:** `POST /router/settings` changes only the fields in the request. A script that relied on omitted fields being reset must now send them explicitly.
- **Model pulls:** a pull is refused with `409 hf_preflight_unverified` when the size of the file cannot be checked on HuggingFace (unknown size, unknown tag, hub unreachable). Send `"skip_preflight": true` to pull anyway.
- **Local GGUF upload:** `pull-url` answers 501 and the `hf-upload` CLI command is disabled, because the bridge has no upload path for local files. Publish a merged file as a single-file repository and use `hf-pull`.
- **Pull progress:** `POST /router/hf/ollama/pull` streams Ollama's progress lines unless the request carries `"stream": false`. A script that expects a single JSON reply must send `"stream": false` or read the stream, as the `hf-pull` CLI command does (progress on stderr, the last line on stdout, exit code 1 when the pull failed).
- **WireGuard peers:** `POST /router/vpn` with `"action": "add_peer"` on a host without `uci` answers `503` (`wireguard_unavailable`) with no `client_conf` or `qr_svg`, instead of `200` with `"peer_registered": false`.
- **CLI:** `codex-setup` writes nothing (and no `.bak`) when the config already has `[profiles.tiiny]`; to merge again, remove that table and every other tiiny table you want renewed. A table the config already has is kept as it is, and the command names it. `hf-pull` treats an argument starting with `-` (other than `--skip-preflight`) or a second model name as a usage error (exit 2), and the CLI refuses a reply larger than 4 MiB.
- **OpenWebUI is private:** `/webapp/9891/...` answers `403` (`openwebui_private`); the same holds for the port set with `--ollama-port`. Use `/router/hf/ollama/*` and `hf.co/` model names on `/v1` instead; a client configuration that pointed at `/webapp/9891/ollama/v1` must point at `/v1`.
- **OpenWebUI admin password:** on first use the bridge signs in with the bootstrap account (`OPENWEBUI_BOOTSTRAP_EMAIL` / `OPENWEBUI_BOOTSTRAP_PASSWORD`), replaces its password and keeps the new one in `/etc/tiiny-bridge/state/openwebui.cred` (mode `0600`). The bootstrap password stops working once the change has gone through. **Do this:** put the bootstrap account, or an account you rotated yourself (`OPENWEBUI_EMAIL` / `OPENWEBUI_PASSWORD`), into `secrets.env`.
- **OpenWebUI sign-up lockdown:** `/health` has a new field `openwebui_locked` (true once OpenWebUI has confirmed that sign-ups are off). **Do this:** if it stays false after the bridge has signed in to OpenWebUI, check the log for `openwebui_lockdown` and turn off sign-ups in the OpenWebUI admin settings yourself.
- **Research:** `POST /router/research` answers `429 research_busy` with `Retry-After: 30` while two research jobs are already running; a script that starts many jobs at once should retry later.
- **WireGuard peer addresses:** `add_peer` without `allowed_ip` gets the next free address in the wg0 subnet instead of `10.66.66.2/32`. An `allowed_ip` that overlaps another peer or the router's own address answers `409` (`wireguard_address_in_use`), and a full subnet answers `409` (`wireguard_subnet_full`). **Do this:** a script that sent a fixed address must leave `allowed_ip` out or send a free one.
- **Hanging reloads:** a `uci` reload (`/etc/init.d/network`, `/etc/init.d/firewall`, `wifi`) that runs longer than 60 seconds is stopped. The VPN or Wi-Fi request then fails and its staged change is reverted.
- **DynDNS domain:** `POST /router/dyndns` answers `400` (`invalid_dyndns_domain`) for a domain that is not an ASCII host name, for example one with non-ASCII letters or an underscore. **Do this:** write an international name in its `xn--` form.
- **Presets and webhooks:** `POST /router/presets` and `/router/webhooks` answer `507` (`preset_storage_full` / `webhook_storage_full`) when a change would make the saved file pass its cap (128 KiB / 64 KiB); delete or shorten entries. Webhook URLs are trimmed of surrounding spaces, and a URL of only spaces answers `400 webhook_url_required` instead of `ssrf_blocked`.
- **OpenWebUI sign-in failure:** if the bridge cannot sign in to OpenWebUI, `hf.co/` requests fail with `502 openwebui_auth_failed` (Anthropic error shape on `/anthropic/*`) instead of reaching OpenWebUI with the device token or unsigned. This holds on every route that takes a model name: `/v1/chat/completions`, `/v1/completions`, `/v1/responses`, `/anthropic/v1/messages`, `/ollama/api/chat` and `/ollama/api/generate`, the fallback chain, agents and the MCP `tiiny_chat` and `local_*` tools. **Do this:** if you see it, check the `OPENWEBUI_*` credentials in `secrets.env` and `openwebui_auth_ok` in `/health`.
- **Other `hf.co/` errors:** an `hf.co/` request first starts a stopped OpenWebUI webapp, so the first request after a stop can take longer. A backend that does not answer gives `503 openwebui_unavailable`, a model that is not pulled `404 model_not_found` with a pull hint, and a GGUF without tool support asked for tools `400 model_no_tools`. A script that matched OpenWebUI's own `401` or a native `404` must match these codes. When the OpenWebUI sign-in or model listing fails, `GET /v1/models` and `/anthropic/v1/models` still answer `200` without the `hf.co/` models and name the reason in the `X-Tiiny-OpenWebUI-Error` header. **Do this:** on `model_not_found`, pull the model with `tiiny-bridge cli hf-pull <hf.co/owner/repo:quant>` or `POST /router/hf/ollama/pull`.
- **Legacy completions for `hf.co/` models:** `POST /v1/completions` with an `hf.co/` model now goes to the OpenWebUI backend's Ollama (`/ollama/v1/completions`) and needs the same `OPENWEBUI_*` credentials as chat. Before, it failed with a native `404`.
- **Vault RAG and `--max-context-chars`:** with a context budget set, the Vault RAG context is cut to the room left in the budget, or left out when there is none, instead of being added on top of an already trimmed request; with no budget it is capped at 16 KiB. Smart routing (`tiiny-auto`) now sees the Vault context when it measures the prompt.
- **Config import:** `POST /router/config/import` writes `/etc/init.d/tiiny-bridge` like `POST /router/settings`, so an imported backup survives a restart. The reply reports `persisted`, `persist_note` and the `skipped` deployment addresses, which are never applied. **Do this:** delete any old `/etc/tiiny-bridge/state/bridge-state.json`; nothing reads it.
- **Audit trail (`GET /router/audit`):** `actor` names the credential the bridge checked (`admin`, `client:<name>`, `kiosk`, `open`, `telegram:<user id>`, `internal`, or `unverified`/`unknown` for denials before authentication) instead of the User-Agent, `X-Tiiny-Client` or `anonymous`; the self-declared name moves to the new `label` field, and `ip` no longer carries the port. New fields: `class` (`admin` or `denial`), `count`, `method`, `path`; a failed admin change shows `error <status>`, `error panic` or `error aborted`. The reply lists admin records only by default; use `?class=denial` or `?class=all` for denials. **Do this:** update scripts that matched the old actor values or parsed `ip` as host:port.

## Settings saved from the WebUI

Saved settings now survive a restart, and a setting the init script cannot carry is reported as not saved. If you run an older copy of `/etc/init.d/tiiny-bridge`, replace it with the shipped `go-bridge/tiiny-bridge.openwrt` so the new settings (`TELEGRAM_ADMIN_USERS`, kiosk token, cloud keys, OpenWebUI credentials) are forwarded to the service. The shipped script also forwards `TIINY_INSECURE_NO_AUTH`, `TIINY_LANG`, `TIINY_MCP_ROOT`, `TIINY_CLOUD_DAILY_TOKEN_BUDGET`, `TIINY_CLOUD_PRICE_PER_M`, `TIINY_FALLBACK_CHAIN`, `TIINY_MODEL_MAP`, `TIINY_VISION_MODEL`, `BRIDGE_LOG_LEVEL` and `TIINY_RESPONSES_MODE`; the responses mode is no longer a fixed `--responses-mode "translate"` argument. With an older init script, saving the responses mode is reported as not saved.

- **Agent scheduler:** `TIINY_AGENT_SCHEDULER` and `TIINY_SCHEDULE_UTC_OFFSET` are new init-script settings; the scheduler stays off unless you turn it on. An old init script does not forward them, so `POST /router/settings` with `agent_scheduler` answers `persisted: false` ("init script does not forward TIINY_AGENT_SCHEDULER"). **Do this:** replace `/etc/init.d/tiiny-bridge` with the shipped one before turning the scheduler on.

## Files on the router

- **Secrets file:** tokens, passwords and API keys are read from `/etc/tiiny-bridge/secrets.env` (mode `0600`), which the shipped init script loads at start, and no longer from variables in `/etc/init.d/tiiny-bridge`. Settings saved through the bridge write their secrets there. **Do this:** move `BRIDGE_AUTH_TOKEN`, `BRIDGE_CLIENT_TOKENS`, `BRIDGE_KIOSK_TOKEN`, `TIINY_API_KEY`, `TIINY_PASSWORD`, `TELEGRAM_BOT_TOKEN`, `TELEGRAM_WEBHOOK_SECRET`, `DYNDNS_TOKEN`, `OPENWEBUI_EMAIL`, `OPENWEBUI_PASSWORD`, `CLOUD_OPENAI_API_KEY` and `CLOUD_ANTHROPIC_API_KEY` from your old init script into that file, one `NAME="value"` per line, and run `chmod 600` on it.
- **Listen address:** the shipped init script listens on `127.0.0.1:11435` and refuses to start on another address without `BRIDGE_AUTH_TOKEN`. **Do this:** after the token is in `secrets.env`, set `LISTEN_ADDR` in the init script (for example `0.0.0.0:11435`) to serve the LAN.
- **State directory:** the bridge state, the crash record, route modes, agent jobs and the OpenWebUI credential live in `/etc/tiiny-bridge/state` (mode `0700`, files `0600`). When that directory cannot be used the bridge writes nothing and keeps the state in memory; it no longer falls back to `/tmp`. **Do this:** make sure `/etc/tiiny-bridge` exists and is writable for the bridge.
- **Binary path:** the init script starts `/usr/bin/tiiny-bridge` (or the path in `TIINY_BRIDGE_BIN`) and no longer prefers a binary in `/tmp/tiiny-bridge`. **Do this:** install the binary to `/usr/bin/tiiny-bridge`.
- **Usage counters:** the bridge writes `token-stats.json` (at most 16 KB, about once an hour and on a graceful stop) to its state directory and restores the counters, cloud-budget day and usage history from it at start. Delete it while the bridge is stopped to reset all counters.
- **Presets and webhooks:** added presets and webhooks are saved to `presets.json` and `webhooks.json` in the state directory. A file larger than its cap (128 KiB / 64 KiB) is ignored at start with one log line, and the built-in presets and no webhooks are used until they are saved again.
- **TLS-auto certificate:** the bridge overwrites the self-signed certificate and key under `/etc/tiiny-bridge` when they do not match, expire within 30 days or do not name the local domain and the DynDNS domain. It checks at start and once a day. **Do this:** if you put your own certificate at those paths, turn TLS-auto off or keep a copy, because it can be replaced.
- **Audit trail on flash (optional):** `--audit-persist` / `TIINY_AUDIT_PERSIST=1` (off by default) saves admin audit records to `/etc/tiiny-bridge/state/audit.jsonl` (mode `0600`), at most 32 KiB together with `audit.jsonl.1`, with at most 30 writes an hour plus one when the bridge stops. Nothing changes unless you turn it on. To turn it off again, remove `TIINY_AUDIT_PERSIST` from the init script or set it to `0`, restart the bridge, then delete `audit.jsonl` and `audit.jsonl.1` if you do not want the saved records.
- **External MCP registry:** `external_mcp.json` (at most 16 KiB) and `external_mcp_tokens.json` (mode `0600`, at most 8338 bytes) appear in the state directory only when a server is first registered, and are read only when `TIINY_EXT_MCP` is not `off`. A server that the current mode does not allow (for example a `public` server while the mode is `lan`) is kept in the file but not used. To remove a server and its token, use `ext-mcp-rm <name>` or `DELETE /router/ext-mcp/<name>`.

## Firmware image (`build-openwrt-wr1043nd-v1.sh`)

- **First boot:** the image's first-boot script sets the hostname, turns off LAN DHCP and disables `radio0`/`wpad` only on a first install, and writes `/etc/tiiny-bridge/first-install-done`, which sysupgrade keeps. After a `sysupgrade` that keeps settings, Wi-Fi, DHCP and hostname stay as the owner left them. A router that already has `/etc/tiiny-bridge` is treated as upgraded.
- **Go toolchain:** the script builds the bridge in `docker.io/library/golang:1.22-alpine` through podman or docker even when a `go` is on PATH. **Do this:** set `GO_BUILD=host` to use the host toolchain.
- **Size check:** a build whose image is larger than `FIRMWARE_PARTITION_SIZE` (8,192,000 bytes) fails. An unknown command-line argument is an error instead of being ignored.
- **Init script after an upgrade:** `/etc/init.d/tiiny-bridge` is kept by sysupgrade, so settings added since an older build are missing from it. **Do this:** compare it with `/rom/etc/init.d/tiiny-bridge`.

## systemd unit

`go-bridge/tiiny-bridge.service` no longer passes `--responses-mode translate`; the default is still `translate`. **Do this:** to use `passthrough`, set `TIINY_RESPONSES_MODE=passthrough` in `/etc/tiiny-bridge.env`.

## Local mode (Claude Code hook)

When `.tiiny/local-mode` exists but cannot be read or parsed, the hook blocks the prompt with a message instead of letting it go to the cloud.

- **Do this:** run `tiiny-bridge cli local off` or `tiiny-bridge cli local on` in the project to write the file again. `TIINY_LOCAL_ON_FAIL=cloud` lets prompts through when local mode fails.
- **Project root:** the hook and `local on`/`off`, `local-status` and `local-session-start` find `.tiiny/local-mode` in parent directories and from `CLAUDE_PROJECT_DIR`, so local mode stays on in subdirectories; `local off` run in a subdirectory also removes a state file in a parent directory.
- **Time and size limits:** the prompt hook gives up after 270 s (installed hook timeout 300 s) and applies `TIINY_LOCAL_ON_FAIL`; each tool output sent to the bridge is cut to 32 KiB and one turn to 512 KiB.
- **Session store on the bridge:** the bridge keeps at most 512 KiB and 8 local sessions (least recently used evicted, 2 h idle expiry kept). A tool loop whose session was evicted gets `409 local_session_expired`; send the prompt again.

## PC runner

`tiiny-bridge cli runner --config ~/.config/tiiny-bridge/runner.json` is new and runs only on a PC: it is not in the router (MIPS) build and exits with code 2 on any system with `/etc/openwrt_release`. It replaces the test-only runner and external MCP registry stubs, which are gone. The runner refuses `TIINY_RUNNER_TOKEN` in `env_allow`. Nothing changes until you start one. `scripts/verify.sh` now fails when a runner symbol is in the router build, and prints the size change when `VERIFY_SIZE_BASELINE` names a file with an earlier size.

- **Do this:** to use it, follow [pc-runner.md](pc-runner.md): set `TIINY_EXT_MCP=lan` (or `all`) and `BRIDGE_AUTH_TOKEN` on the bridge, then register the runner with `ext-mcp-add ... --network lan`.

## Removed

The first, single-file prototype `bridge.py` is gone; the Go binary `tiiny-bridge` is the only implementation.

- **If a service or script still starts `bridge.py`:** start `tiiny-bridge` instead; its flags and environment variables are listed in [CONFIGURATION.md](CONFIGURATION.md).
