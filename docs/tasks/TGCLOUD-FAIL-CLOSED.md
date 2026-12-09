# TGCLOUD-FAIL-CLOSED — Runtime secrets only

## Goal

Require Telegram Serverless bridge configuration to come from `kv`, never from source-code placeholders.

## Definition of Done

- `BRIDGE_URL` and `BRIDGE_AUTH_TOKEN` source fallbacks are removed.
- `/setup <https-url> <token>` is available to authorized Telegram users.
- The URL and token are stored in `kv`.
- Bridge calls fail clearly when either setting is absent.
- Source JavaScript passes `node --check`.

## Verification

`node --check` passes for `tgcloud/lib/bridge.js` and `tgcloud/handlers/message.js`.
