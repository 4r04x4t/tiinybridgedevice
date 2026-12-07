# Telegram Serverless (`tgcloud`) Bot for `tiiny-bridge`

This folder implements an optional **Telegram Serverless (`tgcloud`)** frontend (`https://core.telegram.org/bots/serverless`) backed by Telegram's V8 isolate and SQLite (`sdk/db`). It stays online 24/7 even when your workstation is offline.

## Prerequisites
1. Expose your router's `tiiny-bridge` (`:11435`) via an HTTPS tunnel (e.g., Cloudflare Tunnel or Tailscale Funnel) with `--bridge-token` enabled.
2. Enable **Serverless** for your bot in `@BotFather`.
   > **Note:** Enabling Telegram Serverless takes over the bot's updates; do not run `getUpdates` polling (`--tg-mode polling`) with the same bot token at the same time.

## Setup & Deploy
1. Edit [tgcloud/lib/bridge.js](tgcloud/lib/bridge.js):
   - Set `BRIDGE_URL` to your HTTPS tunnel URL.
   - Set `BRIDGE_AUTH_TOKEN` to match `--bridge-token` on `tiiny-bridge`.
   - Add your numeric Telegram user ID(s) to `ALLOWED_USER_IDS` (default-deny: unauthorized users are silently ignored by handlers and rejected by Mini App endpoints).
2. Deploy modules and create the SQLite tables:
   ```sh
   cd tgcloud-bot
   npx tgcloud push
   npx tgcloud migrate
   ```

