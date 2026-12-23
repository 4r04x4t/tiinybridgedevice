---
name: add-telegram-command
description: Add or change a Telegram bot command or inline button in go-bridge (telegram*.go). Use when adding a /command, a menu button or callback, an admin-only command, a command that needs a Confirm/Cancel step, a usage hint, the /help list or the Telegram command menu, or bot reply texts (telegram.* keys in locales/en.json, hu.json). Covers dispatch, admin rules (tgUserCommands, tgAdminAllowed, TELEGRAM_ADMIN_USERS), confirmations bound to the requester, reply helpers, handler deadlines, agent privilege and the test fakes. Not for tgcloud-bot/ (the serverless JS bot).
---

# Add or change a Telegram command (go-bridge)

Read [AGENTS.md](../../../AGENTS.md) first. Code style:
[agile-clean-code](../../../skills/agile-clean-code/SKILL.md) (table-driven, small
functions). Symbol map with `file:line`, the test list and the HTTP side:
[reference.md](reference.md). Find every table a command is in:
`sh .claude/skills/add-telegram-command/where.sh /hf_del`.

## 1. How an update flows

1. `startTelegramBot` (polling) and `handleTelegramWebhook` (`POST /telegram/webhook`)
   both call `tgDispatchUpdate` (telegram_polling.go).
2. `tgUpdateJob` drops senders not in `TELEGRAM_ALLOWED_USERS` (`--tg-allowed-users`).
   A message is a control job when its command word is in `tgControlCommands`
   (and it is not forwarded); a button is one unless its data starts with `proc:`.
3. `tgAcquireHandler` takes a slot without waiting; none free means `telegram.busy`.
4. Deadline: `tgUpdateTimeout` = 2 x `--timeout` (4 min assumed when it is 0);
   control jobs get `min(tgControlTimeout, that)` (1 min) in `tgHandlerTimeout`.
5. `handleTGMessage` (telegram.go) or `handleTGCallbackQuery` (telegram_ext.go) runs.
   Both start with `tgUpdateContext`: reply language, sender id, non-admin mark.

Inside `handleTGMessage`, in order: `tgNormalizeCommand` (lower case, no
`@botname`); admin gate; attachments; bare command with a `tgCommandUsage`
entry answers the usage; then the `switch`; its `default` runs `tgCommandReply`
(`tgTextCommand`, then `handleTGExtendedCommand`, then `handleTGAdminCommand`),
then `telegram.unknown_command`; plain text goes to `tgChatWithMemory`.

## 2. Pick the role

- **User-level**: list it in `tgUserCommands` (telegram_admin.go). Everything
  not listed there is admin-only by default (`tgIsAdminCommand`).
- **Admin**: `tgAdminAllowed(ctx, chatID)` = sender is the chat (private chat)
  and `tgIsAdminUser(sender)`. `tgIsAdminUser`: must be allowed; when
  `TELEGRAM_ADMIN_USERS` (`--tg-admin-users`) is empty every allowed user is admin.
  A refused command gets `telegram.admin_only` via `tgRefuseAdminCommand`.
- **Buttons**: callback data that shows admin data or leads to an admin command
  goes into `tgAdminCallbacks`. `tgMenuRows` hides those buttons from non-admins,
  and `handleTGCallbackQuery` refuses them. Do not rely on hiding alone.
- **Secret in the message** (password, token): add the word to
  `tgSecretCommands` and route it like `/login` to `tgHandleSecretCommand`, which
  deletes the message first. A refused one is deleted too.

## 3. Where the handler goes

| Place | Shape | Use when |
|---|---|---|
| `handleTGAdminCommand` (telegram.go) | `case text == "/x"` returns `(string, true)` | Admin commands that return one text. Also reached by `POST /router/telegram/command` and by confirmed commands without their own case. |
| `tgExtendedCommandMatchers` + `handleTGExtendedCommand` (telegram_ext.go) | `{exact:}` or `{prefix:}` row, kind constant | Families of commands with an argument (chat state, local API). Also reached by the HTTP command API. Not for a confirmed command (section 5). |
| `tgTextCommand` (telegram_text_command.go) | `case "/x"` returns `(string, true)` | User-level or model commands that return one text (`/status`, `/load`, `/ask`). Also reached by the HTTP command API. Not for a confirmed command (section 5). |
| `switch` in `handleTGMessage` | calls `b.tgReply(...)` itself | Needs `tgClient` or `msg` (keyboard, photo, message id, async). Not reachable over HTTP. Not for a confirmed command (section 5). |
| `switch` in `handleTGCallbackQuery` | `case data == "menu:x"` | A button. Add it to `tgMenuLayout`, its label key `telegram.menu.<name>`, and the name to the `telegram.menu.` dynamic list in `TestCatalogKeysMatchGoSources`. |

Prefer returning a string. Bridge data goes through `tgLocalJSON` (in-process
`/router/*` call, so the admin gate and OpenAI errors still apply); device calls
through `tgTiinyGet` / `tgTiinyPost`. `TestTGAdminCommandMatrix` fails if a case in its
table starts a host program directly. A new map, queue or buffer must
be bounded ([mips-router-budget](../mips-router-budget/SKILL.md)).

## 4. Bookkeeping list for a new command

- `tgUserCommands` only if users may run it.
- `tgCommandUsage["/x"] = "/x <arg>"` if it needs an argument (bare tap = usage hint).
- `tgHelpSections` (telegram_i18n.go): add it to a section. `/help` filters by role
  with `tgHelpCommands`; `TestTelegramHelpListsEveryHandledCommand` has its own
  list of handled commands: add yours there.
- Command menu: `tgMenuCommands` (names without `/`) plus `telegram.command.<name>`
  in en.json; `tgSetMyCommands` registers user commands for everyone and the full
  list per admin private chat (at most `tgMaxAdminCommandChats` = 32). Also add the
  name to the `dynamic` list in `TestCatalogKeysMatchGoSources`. A menu entry is
  tapped without arguments, so it needs a bare handler or a `tgCommandUsage` entry
  (`TestTelegramEveryRegisteredCommandWorksWhenTapped`).
- `tgControlCommands` only if it runs no inference and answers fast.
- Destructive: section 5.

## 5. Confirmations (destructive commands)

- Add the canonical text to `tgConfirmCommands` (`"/power off"`) or a prefix to
  `tgConfirmPrefixes` (`"/hf_del "`). `tgConfirmationFor` joins fields with single
  spaces, so `/power   off` still needs a confirmation.
- The `case tgNeedsConfirmation(text)` sits after `/wifi_connect `, `/login `,
  `/dyndns ` and `/route`. A command that an earlier
  case matches never asks: keep the words distinct.
- `tgRequestConfirm` stores `pendingConfirm{ChatID, UserID: tgSenderID(ctx), Command}`
  for 2 minutes (store reset when over 32) and sends Confirm (`cfm:<token>`) and
  Cancel (`cxl:<token>`). Admins may also approve over HTTP ([reference.md](reference.md)).
- `cfm:` calls `takeConfirmation(token, chatID, sender)`: only the same chat and
  user consume it. Then `tgExecuteConfirmed` runs `/restart` itself and the others
  through `tgConfirmedReply` (own cases for `/unload_all` and `/router_wifi off`),
  which falls back to `handleTGAdminCommand` only. Put a
  confirmed command there or give it its own case: one handled in
  `handleTGExtendedCommand` or the `handleTGMessage` switch does nothing after
  Confirm and sends no reply. Test that Confirm sends the result (like
  `TestTelegramConfirmedHFDeleteNamesTheModelForTheRoute`).
- Only admin-only commands go into the two confirm tables: `tgExecuteConfirmed`
  does not check admin rights again and `cxl:` has no chat or user check. A
  user-level confirmed command needs both reviewed and a group-chat test.

## 6. Replies

- `tgReply(ctx, client, chatID, text)`: use for the final answer after any slow
  call. It sends on a fresh 30 s budget (`tgReplyBudget`) and says
  `telegram.took_too_long` when the handler deadline passed.
- `tgSendMessage`: quick fixed texts. Scrubs secrets, empty text becomes
  `telegram.empty_reply`, splits by `splitTelegramChunks` at `tgMessageUnits`
  (4000 UTF-16 units, newline preferred). Never split text yourself.
- `tgSendWithKeyboard(ctx, client, chatID, text, rows)` for inline buttons,
  `tgAnswerCallbackQuery` for the toast. Secrets in replies:
  `redactTelegramSecrets` / `redactWireGuardPeerSecrets`.

## 7. Texts, language, agent privilege

- Always `trCtx(ctx, "telegram.x", "name", value)`; the language is the sender's
  `language_code` (`tgLangContext`). Placeholders are `{name}`. Command syntax
  goes through `tgUsage` / `tgUsageFor`: catalog texts may not hold `<` or `>`.
- New key in `go-bridge/locales/en.json` (required, the test checks it) and a
  Hungarian text in `hu.json` (expected; English is only the fallback while one
  is missing). Rules: [docs/TRANSLATING.md](../../../docs/TRANSLATING.md).
- `tgLocalJSON` and `tgChatCompletion` add `withoutAgentAdmin(ctx)` when
  `tgSenderIsNonAdmin(ctx)`: call the bridge through them. Never add
  `withAgentAdmin` on a user-level path; only admin-only `/agent` does.

## 8. Worked example: `/hf_del <id>` (admin, confirmed)

1. Not in `tgUserCommands`, so admin-only; a non-admin gets `telegram.admin_only`.
2. `tgCommandUsage["/hf_del"]`: a bare `/hf_del` answers `Usage: /hf_del <id>`.
3. `tgConfirmPrefixes` holds `"/hf_del "`: `handleTGMessage` calls
   `tgRequestConfirm` with the canonical text. Nothing is deleted yet.
4. The same user presses Confirm: `takeConfirmation`, then `tgConfirmedReply`
   has no `/hf_del` case and calls `handleTGAdminCommand`.
5. `case strings.HasPrefix(text, "/hf_del ")` calls `tgLocalJSON(ctx, DELETE,
   "/router/hf/ollama/delete", {"model": id})`; `tgReply` sends the result.
6. Listed in `tgHelpSections` (`telegram.help.hf`).

Tests: `TestTelegramConfirmedHFDeleteNamesTheModelForTheRoute` (whole flow),
`TestTelegramDestructiveCommandsAlwaysAskFirst`, `TestTelegramConfirmationBelongsToTheRequester`,
`TestTelegramAdminCommandsNeedAnAdmin`, `TestTGAdminCommandMatrix`,
`TestTelegramBareCommandAnswersWithItsUsage`.

## 9. Tests

Write them with [go-bridge-tests](../go-bridge-tests/SKILL.md). Fakes:
`newTGCommandBridge` (records sends and bridge/device calls, stubs
`tgServeLocalOverride`), `newTelegramAdminBridge(t, "7")` (admin 7, user 8),
`sendTelegramText`, `telegramCapture`, `clearTelegramConfirms`,
`useTestTelegramAPI` (swaps `telegramAPIBase`). Cover admin vs user, group chat
refused, the confirmation, the reply text and a matrix case. Placeholder tokens only.

## 10. Finish

- Gate: [verify-gate](../verify-gate/SKILL.md). Add a `**Telegram bot:**` entry
  under `[Unreleased]` in `CHANGELOG.md` (AGENTS.md invariant 7). Commit only when
  asked, with [commit-change](../commit-change/SKILL.md).
- The bot runs on the router; trying it live is the owner's job.
