# Upgrade Notes

Behaviour that changed on purpose in the unreleased version. Read this before replacing a running bridge; each entry says what you may have to do.

## Routing

### `claude-*` models need `auto` or `cloud` route mode
Every client starts in `local` route mode, and in that mode nothing is sent to a cloud API. A request for a `claude-*` model on `/anthropic/v1/messages` is therefore refused with `403` (`permission_error`) instead of being forwarded to the Anthropic API.

- **If you used the hybrid router before:** set the route of each client that should reach the cloud to `auto` or `cloud`. Use the WebUI Routing panel, `tiiny-bridge --cli route <client> auto`, the Telegram `/route <client> auto` command, or `POST /router/route` with `{"client":"<name>","mode":"auto"}`. The token still needs `cloud=true` and the daily cloud budget still applies.
- **If a tool insists on `claude-*` model names but must stay local:** add a per-client alias, for example `POST /router/route/aliases` with `{"client":"<name>","aliases":{"claude-*":"<local model>"}}`. Aliases now apply on the Anthropic path as well.
- An exact alias wins over a wildcard alias (`gpt-4` is no longer resolved through `gpt-4*`).

### Cloud budget counts more
Streamed cloud responses, Anthropic prompt-cache tokens and streamed OpenAI calls now count against `TIINY_CLOUD_DAILY_TOKEN_BUDGET`. The budget is reached sooner than before for the same traffic.

## Access control

### Admin routes need the admin bridge token
With client tokens configured but no `BRIDGE_AUTH_TOKEN`, client tokens used to be accepted on `/router/*`. They are now refused with `401`.

- **Do this:** set `BRIDGE_AUTH_TOKEN` and use it in the WebUI and the CLI.

### No open bridge on the network
The bridge refuses to start on a non-loopback listen address without `BRIDGE_AUTH_TOKEN`. The shipped systemd unit listens on `127.0.0.1` by default.

- **Do this:** set `BRIDGE_AUTH_TOKEN` before using `BRIDGE_LISTEN=0.0.0.0:11435`. `TIINY_INSECURE_NO_AUTH=true` is the explicit opt-out for an isolated test network.

### Client tokens are limited in MCP and agents
Over HTTP, a client or ephemeral token may only call the read-only MCP tools. The `local_*` file tools and every unknown tool need the admin token. An agent started with a client token cannot use admin-only tools, and tools listed in an agent's `approvals` only run inside a durable job that an admin approved.

### Agents follow the caller's route mode
An agent run started over HTTP (`tiiny-agent:<name>` models, `/a2a/tasks`, MCP `agent_run`, `/router/agents/*`) inherits the strictest network policy of `--offline`, the calling client's route mode and its parent agent. Because every client starts in `local` mode, such runs have no web tools (`web_search`, `web_fetch`, `http_request`) until that client's route is `auto` or `cloud`. Telegram and scheduled jobs are not affected.

- **Do this:** set the route of the client that runs web-using agents to `auto`.

### Local file tools need an explicit root on the bridge
On the HTTP MCP endpoint and inside agent runs, the `local_*` tools that read files are refused unless `TIINY_MCP_ROOT` names the directory they may read; `/` is never accepted. The stdio MCP server on a PC keeps using its working directory.

### Durable agent jobs
Job ids are random strings, a non-admin token can read only the jobs it created, a job task longer than 8 KiB is rejected, and at most 20 finished jobs are kept. A job found running or queued on disk after a restart is reported as failed.

### Device system paths are admin-only on every spelling
`/manage/auth/sys/...` and `/manage/wifi/sys/...` are treated like `/api/v1/sys/...`, and control-plane paths with empty or dot segments are rejected with `400`.

## Device discovery

The bridge no longer switches to a device just because a host answered the LAN discovery broadcast. Only the configured address or the peer of a directly connected USB link is selected automatically.

- **If your Tiiny is reached over the LAN or Wi-Fi:** set `TIINY_DEVICE_IP` or `TIINY_WIFI_IP`, or choose the device once with the WebUI "Scan" list ("Use") or the Telegram `/use_device` command.
- `/health` reports the state recorded by the monitor loop (up to about 20 seconds old) and no longer probes the device itself.

## Telegram bot

- **Language:** replies that were hard-coded in Hungarian are English by default. The bot answers in the sender's Telegram language when a translation exists; set `--lang hu` / `TIINY_LANG=hu` to make Hungarian the default for everyone.
- **Admin commands:** they are accepted only in the admin's private chat with the bot, not in groups. Set `TELEGRAM_ADMIN_USERS` (or the "Admin User IDs" field in the WebUI) to limit admin commands to named users; without it every allowed user remains an admin.
- **Confirmations:** `/hf_del` now asks for confirmation, and a Confirm button only works for the user who requested the action.
- **`/use_device`:** it accepts only a bare IP address from a private, link-local or CGNAT range. A host name, an address with a port, a public address or loopback is refused.
- **Size limits:** photos above 2 MiB, audio above 8 MiB and forwarded text documents above 128 KiB are refused or cut with a message. Detached Telegram jobs (`X-Tiiny-Telegram-Chat-ID`) are limited to two at a time and a 512 KiB request body.

## WebUI

- **Kiosk view (`?kiosk=1`):** it no longer uses a bridge token saved in the normal view. Type the kiosk token (`BRIDGE_KIOSK_TOKEN`) into the kiosk view itself; it is kept only for that browser tab, so it must be entered again after the tab is closed. The page sends only GET and HEAD requests there.
- **Confirmations:** Vault and fallback model delete, Unload All, Clear Logs, router Wi-Fi off and the "Save & Restart" buttons ask before they act.
- **Content-Security-Policy:** inline scripts and inline event handlers are blocked. A browser extension or a custom snippet that injected inline code into the page will stop working.

## Credentials sent upstream

Once the bridge has any bridge, client or kiosk token configured, a caller's own `Authorization` / `x-api-key` is never forwarded to the device. If the bridge has no device token or password yet, upstream requests then carry no credential.

- **Do this:** log the bridge in to the device (`TIINY_PASSWORD` or the WebUI login) so it holds its own device token.

## Router administration and model management

- **Wi-Fi off:** `POST /router/wifi` must carry `"enabled": false` together with `"confirm": "WIFI_OFF"`. The WebUI and the Telegram bot send it after their confirmation step; a script of your own must add the field.
- **Settings:** `POST /router/settings` changes only the fields in the request. A script that relied on omitted fields being reset must now send them explicitly.
- **Model pulls:** a pull is refused with `409 hf_preflight_unverified` when the size of the file cannot be checked on HuggingFace (unknown size, unknown tag, hub unreachable). Send `"skip_preflight": true` to pull anyway.
- **Local GGUF upload:** `pull-url` answers 501 and the `hf-upload` CLI command is disabled, because the bridge has no upload path for local files. Publish a merged file as a single-file repository and use `hf-pull`.

## Settings saved from the WebUI

Saved settings now survive a restart, and a setting the init script cannot carry is reported as not saved. If you run an older copy of `/etc/init.d/tiiny-bridge`, replace it with the shipped `go-bridge/tiiny-bridge.openwrt` so the new settings (`TELEGRAM_ADMIN_USERS`, kiosk token, cloud keys, OpenWebUI credentials) are forwarded to the service.
