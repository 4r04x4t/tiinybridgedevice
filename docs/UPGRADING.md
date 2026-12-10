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
Requests to `/router/*` (except `/router/about`), to the device's system paths (`/api/v1/sys/...`, also through `/manage/auth/` and `/manage/wifi/`) and to `unload_all` are answered with `403` (`admin_lan_only`) unless they come from loopback, a private or link-local address, or the `100.64.0.0/10` range that Tailscale uses. No setting turns this off.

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

### `/v1/batch` runs as the caller
The items of a batch are executed with the token that submitted the batch, not with the admin token. The caller's quota, its `cloud` scope and its usage accounting apply to every item.

- **If a batch relied on admin rights:** submit it with a token that has the rights its items need.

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
Job ids are random strings, a non-admin token can read only the jobs it created, a job task longer than 8 KiB is rejected, and at most 20 finished jobs are kept. A job found running or queued on disk after a restart is reported as failed. Jobs waiting for approval are bounded too: only the newest 20 keep waiting, none longer than 24 hours; the others become `expired` and can no longer be approved. An admin can name the client that may poll a job with `"client": "<name>"`. Runs report the tools they could not use in `tools_unavailable`. The MCP methods `resources/read` and `prompts/get` need the admin token over HTTP.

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
- **`/route`:** a change needs a client name and a mode (`/route <client> <local|cloud|auto> [duration]`), it is an admin command, and every change asks for confirmation. `/route` alone shows the bot's own mode and `/route <client>` shows that client's mode.
- **Roles in what users see:** `/help`, the command menu and the pinned dashboard show non-admins only the user-level commands; the last error line and the Logs button appear only in admin chats. `/model tiiny-agent:<name>` is admin-only. `/about` is open to all users.
- **Long requests:** a handler may run for twice the request timeout (480 seconds by default); after that the user gets a "took too long" message. The same holds for a detached job (`X-Tiiny-Telegram-Chat-ID`), which keeps one of the two job slots for that long.
- **Alerts:** bridge alerts (component health, auth lockouts, cloud budget) go only to the admins' private chats: `TELEGRAM_ADMIN_USERS`, or every allowed user when it is empty. Allowed users who are not admins stop receiving them.
- **Menu:** non-admins no longer see the Logs and Benchmark buttons in `/menu`, and pressing an old Benchmark button answers "admin only".
- **Size limits:** photos above 2 MiB, audio above 8 MiB and forwarded text documents above 128 KiB are refused or cut with a message. Detached Telegram jobs (`X-Tiiny-Telegram-Chat-ID`) are limited to two at a time and a 512 KiB request body.

### Telegram Serverless (`tgcloud-bot`)
The serverless bot no longer reads the bridge address and token from placeholders in its code. Until both are stored, every bridge call answers with a set-up message.

- **Do this:** send `/setup <https-url> <token>` to the bot once from an allowed account. The address must be HTTPS; the bot deletes the message that carried the token, and the chat that sent it receives the bridge outage notices.

## WebUI

- **New layout:** seven tabs instead of ten, with the same functions: Overview, Models, Chat (chat, Vault files, agents), Media, Connect (client configuration, Telegram, API tester), Network (Wi-Fi, WireGuard, HTTPS/DynDNS) and System (Tiiny login, bridge settings, router, danger zone). The token field, language and theme are behind the Settings button in the header; it opens by itself after a `401`.
- **Client name:** the page sends `X-Tiiny-Client: webui`. To let the WebUI reach the cloud or give its agents web tools, set the route of `webui` in the Routing panel.
- **Kiosk view (`?kiosk=1`):** it no longer uses a bridge token saved in the normal view. Type the kiosk token (`BRIDGE_KIOSK_TOKEN`) into the kiosk view itself; it is kept only for that browser tab, so it must be entered again after the tab is closed. The page sends only GET and HEAD requests there.
- **Confirmations:** Vault and fallback model delete, Unload All, Clear Logs, router Wi-Fi off and the "Save & Restart" buttons ask before they act.
- **Content-Security-Policy:** inline scripts and inline event handlers are blocked. A browser extension or a custom snippet that injected inline code into the page will stop working.

## Replies

`X-Tiiny-Served-By` and `X-Tiiny-Degraded` are sent only with a model reply, never with an error; on `/anthropic/v1/messages` a local model reply carries `local:<model>` for every model name, not only for `tiiny-auto`. Errors from `/router/agents/*` and `/a2a/tasks` are `{"error":{"message","type","code"}}` instead of `{"error":"text"}`, and a `405` carries an `Allow` header; a script that read the error as a string must read `error.message`. Denying or cancelling an agent job that has already finished answers `409 job_finished`. On `/v1/responses` (translate mode) an upstream reply above 4 MiB is refused with `502 upstream_response_too_large`. When a structured-output repair call fails, the model's first reply is returned. A JSON schema that needs more than 50,000 validation steps is not validated.

## Request body size

- **Cap:** `--max-body-bytes` / `TIINY_MAX_BODY_BYTES` sets the request body cap: 4 MiB by default and 1 MiB in the shipped OpenWrt init script. A request whose `Content-Length` is over the cap is answered `413 request_too_large` before authentication and before any queue (Anthropic error shape on `/anthropic/*`), so an unauthenticated client sending such a body sees 413, not 401. **Do this:** a client that sends large images or very long histories to the router must stay under 1 MiB or the owner raises `TIINY_MAX_BODY_BYTES` (each extra MiB costs several MiB of router RAM).
- **Cloud routes:** over-cap bodies get `413` instead of `400 cloud_request_body` or `502 cloud_upstream_error`. In route mode `cloud`, bodies the bridge streams to the cloud unread (`/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/v1/responses`, `/v1/embeddings`) keep a 4 MiB cap even where the configured cap is lower.
- **Queue:** with `--web-tools`, `/v1/chat/completions` requests wait in the inference queue before their body is read.
- **Memory limit:** the shipped init script sets `GOMEMLIMIT=8MiB`. A kept `/etc/init.d/tiiny-bridge` from an older build still says `14MiB`; compare it with `/rom/etc/init.d/tiiny-bridge` after an upgrade.

## Large numbers

A JSON integer above 2147483647 in Anthropic `max_tokens`, agent `max_tokens` / `max_completion_tokens`, MCP `tiiny_chat` / `local_*` `max_tokens` or a model listing's context window is clamped to 2147483647 on every platform. 64-bit builds used to forward the raw value and the router wrapped it. Values within that range are unchanged.

## Credentials sent upstream

Once the bridge has any bridge, client or kiosk token configured, a caller's own `Authorization` / `x-api-key` is never forwarded to the device. If the bridge has no device token or password yet, upstream requests then carry no credential. This also holds for `--lan-passthrough` and `/webapp/<port>/`; the TiinyOS compatibility listeners still pass the desktop client's own session on.

- **Do this:** log the bridge in to the device (`TIINY_PASSWORD` or the WebUI login) so it holds its own device token.

## Router administration and model management

- **Wi-Fi off:** `POST /router/wifi` must carry `"enabled": false` together with `"confirm": "WIFI_OFF"`. The WebUI and the Telegram bot send it after their confirmation step; a script of your own must add the field.
- **Settings:** `POST /router/settings` changes only the fields in the request. A script that relied on omitted fields being reset must now send them explicitly.
- **Model pulls:** a pull is refused with `409 hf_preflight_unverified` when the size of the file cannot be checked on HuggingFace (unknown size, unknown tag, hub unreachable). Send `"skip_preflight": true` to pull anyway.
- **Local GGUF upload:** `pull-url` answers 501 and the `hf-upload` CLI command is disabled, because the bridge has no upload path for local files. Publish a merged file as a single-file repository and use `hf-pull`.
- **Pull progress:** `POST /router/hf/ollama/pull` streams Ollama's progress lines unless the request carries `"stream": false`. A script that expects a single JSON reply must send `"stream": false` (the `hf-pull` CLI command does) or read the stream.
- **WireGuard peers:** `POST /router/vpn` with `"action": "add_peer"` on a host without `uci` answers `503` (`wireguard_unavailable`) with no `client_conf` or `qr_svg`, instead of `200` with `"peer_registered": false`.
- **CLI:** `codex-setup` writes nothing (and no `.bak`) when the config already has `[profiles.tiiny]`; remove that table to merge again. `hf-pull` treats an argument starting with `-` (other than `--skip-preflight`) or a second model name as a usage error (exit 2), and the CLI refuses a reply larger than 4 MiB.
- **OpenWebUI is private:** `/webapp/9891/...` answers `403` (`openwebui_private`); the same holds for the port set with `--ollama-port`. Use `/router/hf/ollama/*` and `hf.co/` model names on `/v1` instead; a client configuration that pointed at `/webapp/9891/ollama/v1` must point at `/v1`.
- **OpenWebUI admin password:** on first use the bridge signs in with the bootstrap account (`OPENWEBUI_BOOTSTRAP_EMAIL` / `OPENWEBUI_BOOTSTRAP_PASSWORD`), replaces its password and keeps the new one in `/etc/tiiny-bridge/state/openwebui.cred` (mode `0600`). The bootstrap password stops working once the change has gone through. **Do this:** put the bootstrap account, or an account you rotated yourself (`OPENWEBUI_EMAIL` / `OPENWEBUI_PASSWORD`), into `secrets.env`.

## Settings saved from the WebUI

Saved settings now survive a restart, and a setting the init script cannot carry is reported as not saved. If you run an older copy of `/etc/init.d/tiiny-bridge`, replace it with the shipped `go-bridge/tiiny-bridge.openwrt` so the new settings (`TELEGRAM_ADMIN_USERS`, kiosk token, cloud keys, OpenWebUI credentials) are forwarded to the service. The shipped script also forwards `TIINY_INSECURE_NO_AUTH`, `TIINY_LANG`, `TIINY_MCP_ROOT`, `TIINY_CLOUD_DAILY_TOKEN_BUDGET`, `TIINY_CLOUD_PRICE_PER_M`, `TIINY_FALLBACK_CHAIN`, `TIINY_MODEL_MAP`, `TIINY_VISION_MODEL`, `BRIDGE_LOG_LEVEL` and `TIINY_RESPONSES_MODE`; the responses mode is no longer a fixed `--responses-mode "translate"` argument. With an older init script, saving the responses mode is reported as not saved.

## Files on the router

- **Secrets file:** tokens, passwords and API keys are read from `/etc/tiiny-bridge/secrets.env` (mode `0600`), which the shipped init script loads at start, and no longer from variables in `/etc/init.d/tiiny-bridge`. Settings saved through the bridge write their secrets there. **Do this:** move `BRIDGE_AUTH_TOKEN`, `BRIDGE_CLIENT_TOKENS`, `BRIDGE_KIOSK_TOKEN`, `TIINY_API_KEY`, `TIINY_PASSWORD`, `TELEGRAM_BOT_TOKEN`, `TELEGRAM_WEBHOOK_SECRET`, `DYNDNS_TOKEN`, `OPENWEBUI_EMAIL`, `OPENWEBUI_PASSWORD`, `CLOUD_OPENAI_API_KEY` and `CLOUD_ANTHROPIC_API_KEY` from your old init script into that file, one `NAME="value"` per line, and run `chmod 600` on it.
- **Listen address:** the shipped init script listens on `127.0.0.1:11435` and refuses to start on another address without `BRIDGE_AUTH_TOKEN`. **Do this:** after the token is in `secrets.env`, set `LISTEN_ADDR` in the init script (for example `0.0.0.0:11435`) to serve the LAN.
- **State directory:** the bridge state, the crash record, route modes, agent jobs and the OpenWebUI credential live in `/etc/tiiny-bridge/state` (mode `0700`, files `0600`). When that directory cannot be used the bridge writes nothing and keeps the state in memory; it no longer falls back to `/tmp`. **Do this:** make sure `/etc/tiiny-bridge` exists and is writable for the bridge.
- **Binary path:** the init script starts `/usr/bin/tiiny-bridge` (or the path in `TIINY_BRIDGE_BIN`) and no longer prefers a binary in `/tmp/tiiny-bridge`. **Do this:** install the binary to `/usr/bin/tiiny-bridge`.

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

## Removed

The first, single-file prototype `bridge.py` is gone; the Go binary `tiiny-bridge` is the only implementation.

- **If a service or script still starts `bridge.py`:** start `tiiny-bridge` instead; its flags and environment variables are listed in [CONFIGURATION.md](CONFIGURATION.md).
