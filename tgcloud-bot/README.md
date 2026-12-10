# Telegram Serverless (`tgcloud`) Bot for `tiiny-bridge`

This folder implements an optional **Telegram Serverless (`tgcloud`)** frontend (`https://core.telegram.org/bots/serverless`) backed by Telegram's V8 isolate and SQLite (`sdk/db`). It stays online 24/7 even when your workstation is offline.

## Prerequisites
1. Expose your router's `tiiny-bridge` (`:11435`) via an HTTPS tunnel (e.g., Cloudflare Tunnel or Tailscale Funnel) with `--bridge-token` enabled.
2. Enable **Serverless** for your bot in `@BotFather`.
   > **Note:** Enabling Telegram Serverless takes over the bot's updates; do not run `getUpdates` polling (`--tg-mode polling`) with the same bot token at the same time.

## Setup & Deploy
1. Add your numeric Telegram user ID(s) to `ALLOWED_USER_IDS` in [tgcloud/lib/bridge.js](tgcloud/lib/bridge.js), or insert them into `allowed_users` after migration. Access is default-deny.
   The IDs in `ALLOWED_USER_IDS` are admins. A row in `allowed_users` is an admin only with `role` set to `admin` (`UPDATE allowed_users SET role = 'admin' WHERE user_id = <id>;`); with the default role `user` it may run only the user commands that the Go bot also allows every user (`/status`, `/models`, `/usage`, `/ask`, chat and the like). Admin commands, `/setup`, the Logs and Benchmark buttons and confirmations work only for an admin, and only in the admin's private chat with the bot; user commands work in any allowed chat. The Mini App approvals and model commands need an admin too.
   Every request reaches the bridge with the admin bridge token. For a user, and for an admin outside their private chat, tgcloud sends `"sender_admin": false` with every bot command (`POST /router/telegram/command`), so the bridge handles it as from a user of its own bot: it refuses admin commands and runs agents without admin rights. With a bridge that honours the field (its reply says so; tgcloud asks once with `/whoami` and remembers the answer for an hour), users may run `/research` and `/preset use` of a preset with an agent model, as in the Go bot; with an older bridge tgcloud refuses both, so upgrade the bridge first. `/model tiiny-agent:...` (agent models are `tiiny-agent` and `tiiny-agent:<name>`) stays refused for users, as in the Go bot, and so does an agent model in the Mini App `ask` and `settings` endpoints, which call `/v1/chat/completions` directly. Give at least one account admin rights before the first `/setup`.
2. Deploy modules and create the SQLite tables:
   ```sh
   cd tgcloud-bot
   npx tgcloud push
   npx tgcloud migrate
   ```
3. From an admin account, in a private chat with the bot, run `/setup <https-url> <token>`. The bridge URL and bearer token are stored in `kv`; never commit or deploy them in source. Any command that runs before `/setup` fails with a clear setup instruction.

Long inference requests are deduplicated by Telegram update ID and queued through the `bridge_reply` task. The task retries after 30 seconds, 2 minutes, 10 minutes, and 1 hour, keeps only pending/failed request state in SQLite, and uses the bridge's asynchronous `X-Tiiny-Telegram-Chat-ID` delivery so the serverless handler returns immediately.

`DEFAULT_MODEL` in [tgcloud/lib/bridge.js](tgcloud/lib/bridge.js) is the model of plain chat, inline queries and Mini App asks without a saved model, for every user. Leave it empty (the bridge picks its own default) or set an ordinary model. An agent model (`tiiny-agent`, `tiiny-agent:<name>`) there is ignored with an error in the log, because it would run an agent with admin rights for every user.

The no-build Mini App is in `dist/index.html`. It uses Telegram-verified endpoint calls for Dashboard, Chat, Models, and pending approvals; no bridge token is embedded in static files. Run `node --test tgcloud/tests/*.test.mjs` before `npx tgcloud push`.

Serverless callbacks now forward the bridge menu/approval actions and hold two-minute 2FA confirmations in `kv` for dangerous bot commands. Inline queries are default-deny, use the same bridge runtime, and cache only personalized results.

The tgcloud schema now includes roles/quotas, per-chat settings, bounded chat history, usage, alerts, and pending requests. Mini App endpoints `history` and `settings` expose the per-user state, while `/ask` applies saved model/system settings and prunes each chat to the newest 100 exchanges.

