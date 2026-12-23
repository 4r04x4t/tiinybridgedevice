# add-telegram-command: reference

Line numbers were read at commit `fd018f7` and drift; grep the symbol
(`rg -n "symbolName" go-bridge/`) before you trust one.

## Symbols (go-bridge/)

| Symbol | File:line | What it does |
|---|---|---|
| `handleTelegramWebhook` | telegram.go:93 | Webhook entry, calls `tgDispatchUpdate` (telegram.go:111) |
| `startTelegramBot` | telegram.go:115 | Polling loop; calls `tgSetMyCommands` (127) and `tgDispatchUpdate` (147) |
| `splitTelegramChunks`, `utf16Len` | telegram.go:168, 160 | Split by UTF-16 units, prefer a newline in the second half |
| `handleTGMessage` | telegram.go:255 | Message dispatch: gate 261, bare usage 268, switch 272, confirm case 312, default 343 |
| `handleTGAdminCommand` | telegram.go:613 | Admin command table; `/hf_del` case at 650 |
| `tgTiinyGet`, `tgTiinyPost` | telegram.go:769, 777 | Device call, reply `HTTP <code>\n<body>` |
| `tgApplySetting`, `tgSettings` | telegram_set.go:48, 17 | `/set` keys to env names and value parsers (new setting: [add-setting](../add-setting/SKILL.md)) |
| `redactTelegramSecrets`, `redactWireGuardPeerSecrets` | telegram.go:893, 907 | Strip secrets from `/client_config` and `/wg_peer` replies |
| `tgUserCommands` | telegram_admin.go:14 | User-level commands; all others are admin |
| `tgAdminCallbacks` | telegram_admin.go:23 | Admin-only button data (`menu:logs`, `menu:bench`) |
| `tgCommandWord`, `tgIsAdminCommand` | telegram_admin.go:27, 36 | Lower-case command word without `@bot` |
| `tgIsAdminUser` | telegram_admin.go:45 | Allowed and (no admin list, or in `TELEGRAM_ADMIN_USERS`) |
| `tgAdminAllowed` | telegram_admin.go:59 | `tgSenderID(ctx) == chatID && tgIsAdminUser` |
| `tgUpdateContext` | telegram_admin.go:70 | Language, sender, `tgNonAdminKey` mark |
| `tgSenderIsNonAdmin` | telegram_admin.go:81 | Reads the mark; false for the HTTP command API |
| `tgNormalizeCommand` | telegram_commands.go:15 | `/Load@my_bot X` becomes `/load X` |
| `tgCommandUsage`, `tgUsageFor` | telegram_commands.go:27, 59 | Syntax hints for commands with an argument |
| `tgMaxAdminCommandChats`, `tgCommandSetupBudget` | telegram_commands.go:66-67 | 32 admin chats, 30 s for `setMyCommands` |
| `tgMenuCommands`, `tgMenuCommandList` | telegram_commands.go:72, 76 | Telegram command menu; bridge default language |
| `tgAdminChats`, `tgSetMyCommands` | telegram_commands.go:90, 104 | Default scope gets user commands; each admin chat gets all |
| `tgLangContext`, `tgUsage` | telegram_i18n.go:11, 21 | Sender language; `telegram.usage` with the syntax |
| `tgHelpSections`, `tgHelpCommands`, `tgHelpText` | telegram_i18n.go:32, 54, 69 | `/help`, filtered by role |
| `tgMenuButton` | telegram_i18n.go:103 | Label key `telegram.menu.<name>` |
| `tr`, `(*i18nCatalog).tr` | i18n.go:336, 217 | `{name}` placeholders, one pass; requested language, then English, then the key itself |
| `trCtx`, `withLang`, `langFromContext` | i18n.go:356, 344, 349 | Text in the context language |
| `pendingConfirm` | telegram_ext.go:41 | `ChatID`, `UserID`, `Command`, `ExpiresAt` |
| `tgSendWithKeyboard`, `tgAnswerCallbackQuery` | telegram_ext.go:81, 89 | Inline keyboard; button toast |
| `tgMenuLayout`, `tgMenuRows`, `tgSendMenu` | telegram_ext.go:97, 105, 123 | Menu buttons, admin buttons only for admins |
| `tgRequestConfirm` | telegram_ext.go:131 | Stores the pending action, sends `cfm:` / `cxl:` |
| `handleTGCallbackQuery` | telegram_ext.go:149 | Admin button gate 156, `proc:` 161, switch 167 |
| `tgExecuteConfirmed` | telegram_ext.go:198 | `/route` and `/restart`, else `tgConfirmedReply` |
| `tgConfirmedReply` | telegram_text_command.go:72 | Own cases, else `handleTGAdminCommand`; also used by the HTTP command API |
| `tgCommandReply`, `tgTextCommand` | telegram_text_command.go:14, 24 | Commands that return one text, shared by the bot and the HTTP command API |
| `handleTGExtendedCommand`, `tgExtendedCommandMatchers` | telegram_ext.go:311, 349 | Exact/prefix table of extended commands |
| `handleTGAgentCommand` | telegram_ext.go:423 | `/agent`, runs with `withAgentAdmin` |
| `handleTGRouteCommand` | telegram_ext.go:495 | `/route`, validates, then `tgRequestConfirm` |
| `handleRouterTelegramCommand` | telegram_ext.go:536 | `POST /router/telegram/command` |
| `tgSecretCommands`, `tgRefuseAdminCommand`, `tgHandleSecretCommand` | telegram_ext.go:588, 594, 605 | Delete secret-bearing messages |
| `withTGSender`, `tgSenderID` | telegram_ext.go:636, 643 | Sender user id in the context |
| `tgConfirmCommands`, `tgConfirmPrefixes` | telegram_ext.go:652, 660 | Commands that need a confirmation |
| `tgConfirmationFor`, `takeConfirmation`, `tgNeedsConfirmation` | telegram_ext.go:665, 681, 699 | Canonical text; chat and user bound take |
| `handleRouterTelegramApprovals`, `takeTGApproval` | telegram_approvals.go:19, 80 | Approve or reject a pending action over HTTP |
| `tgMaxUpdateHandlers` ... `tgControlTimeout` | telegram_polling.go:13-20 | 4 handlers, 2 control, 2 busy replies, 4 min default, 1 min control |
| `tgControlCommands` | telegram_polling.go:33 | Commands with their own handler allowance |
| `tgUpdateJob` | telegram_polling.go:59 | Allowlist check, control flag |
| `tgUpdateTimeout`, `tgHandlerTimeout` | telegram_polling.go:101, 112 | 2 x upstream timeout; control capped |
| `tgDispatchUpdate`, `tgReplyBusy` | telegram_polling.go:143, 168 | Goroutine per update with its deadline; busy answer |
| `tgMessageUnits`, `tgReplyBudget` | telegram_send.go:24, 26 | 4000 UTF-16 units; 30 s reply budget |
| `tgSendMessage`, `tgReply` | telegram_send.go:140, 248 | Scrub, split, send; deadline-safe final reply |
| `telegramAPIBase` | telegram_status.go:40 | Bot API base URL (tests swap it) |
| `tgServeLocalOverride`, `tgLocalJSON`, `tgChatCompletion` | telegram_local.go:42, 52, 90 | In-process bridge calls; `withoutAgentAdmin` for non-admins |
| `withoutAgentAdmin`, `withAgentAdmin` | agent_privilege.go:39, 47 | Withhold / grant agent admin privilege |
| `--tg-token`, `--tg-allowed-users`, `--tg-admin-users` | main.go:1385-1387 | `TELEGRAM_BOT_TOKEN`, `TELEGRAM_ALLOWED_USERS`, `TELEGRAM_ADMIN_USERS` |
| `--timeout` | main.go:1371 | Upstream timeout in seconds, default 240 |

## The HTTP side

- `POST /router/telegram/command` (`handleRouterTelegramCommand`) is an admin
  route (`isAdminRoute`, main.go:514: every `/router/` path except
  `/router/about`). It answers the bare usage, runs a command of the confirm
  tables through `tgConfirmedReply` without asking (the admin token holder is
  trusted), then `tgCommandReply`. Any other text that starts with `/` answers
  `telegram.unknown_command`, also the ones that only the `handleTGMessage`
  switch runs (`/img`, `/tts`, `/hf_pull`, `/route`); the rest is a chat
  reply. Its context has no Telegram sender, so
  `tgSenderIsNonAdmin` is false, and the language comes from `Accept-Language`.
- `GET /router/telegram/approvals` lists pending confirmations;
  `POST /router/telegram/approvals/<id>` with `{"action":"approve"}` runs
  `tgExecuteConfirmed`, `"reject"` sends `telegram.confirm.canceled`.
- `cxl:<token>` deletes the pending entry without the chat and user check of
  `takeConfirmation`, and `tgExecuteConfirmed` does not check admin rights again.
  Both are safe only while every command in `tgConfirmCommands` and
  `tgConfirmPrefixes` is admin-only (admin private chats), so keep it that way.

## Locale keys used by this flow (go-bridge/locales/en.json)

`telegram.admin_only`, `telegram.busy`, `telegram.took_too_long`,
`telegram.empty_reply`, `telegram.reply_incomplete`, `telegram.unknown_command`,
`telegram.usage` (`{usage}`), `telegram.confirm.prompt` / `.button`
(`{command}`), `telegram.confirm.cancel`, `.canceled`, `.expired`,
`.invalid_route`, `telegram.menu.title`, `telegram.menu.<name>`,
`telegram.command.<name>`, `telegram.help.title`, `telegram.help.<section>`.

`TestCatalogKeysMatchGoSources` (telegram_i18n_test.go:296) fails when Go uses
a `telegram.*` key missing from en.json, or en.json has a `telegram.*` key no
Go file uses. Keys built at run time (`"telegram.command." + name`) count as
used through their prefix; its `dynamic` map (line 337) lists the names that
must exist, so extend it with a new menu command or button.

## Tests (go-bridge/)

| Test or helper | File:line | Checks |
|---|---|---|
| `newTGCommandBridge` | telegram_coverage_test.go:108 | Bot with user `tgTestChat` (admin), recording fake for sends, device and in-process bridge calls |
| `tgAdminCommandCases`, `TestTGAdminCommandMatrix` | telegram_coverage_test.go:253, 321 | Reply and calls of each `handleTGAdminCommand` case; no host programs |
| `TestTGExtendedCommandMatrix`, `TestTGMessageDispatchMatrix` | telegram_coverage_test.go:180, 398 | Extended table; full message dispatch |
| `newTelegramAdminBridge`, `sendTelegramText`, `pendingTelegramConfirms` | telegram_admin_test.go:12, 27, 33 | Admin 7, user 8, counts device calls |
| `TestTelegramAdminCommandsNeedAnAdmin` | telegram_admin_test.go:39 | Non-admin gets admin-only and no effect (incl. `/command_added_later`) |
| `TestTelegramAdminRules` | telegram_admin_test.go:73 | Private chat only, empty admin list, admin must be allowed, admin button |
| `telegramCapture`, `clearTelegramConfirms` | telegram_confirm_test.go:13, 34 | Captures Bot API bodies; resets `tgConfirmStore` |
| `TestTelegramDestructiveCommandsAlwaysAskFirst` | telegram_confirm_test.go:45 | Canonical form, user and chat stored, `cfm:` keyboard sent |
| `TestTelegramConfirmationBelongsToTheRequester` | telegram_confirm_test.go:86 | Another member cannot confirm or burn it |
| `TestTelegramConfirmedHFDeleteNamesTheModelForTheRoute` | telegram_hf_del_test.go:13 | `/hf_del` end to end, body checked by the route decoder |
| `TestTelegramMenuShowsAdminButtonsOnlyToAdmins`, `TestTelegramBenchmarkButtonIsAdminOnly` | telegram_menu_roles_test.go:9, 39 | Button visibility and refusal |
| `TestTelegramBareCommandAnswersWithItsUsage` | telegram_bookkeeping_test.go:42 | Bare command answers its usage |
| `TestTelegramEveryRegisteredCommandWorksWhenTapped` | telegram_bookkeeping_test.go:67 | Every `tgMenuCommands` entry answers |
| `TestTelegramHelpListsEveryHandledCommand`, `TestTelegramHelpForANonAdminListsOnlyUserCommands` | telegram_bookkeeping_test.go:102, 123 | `/help` per role |
| `TestTelegramRegistersAdminCommandsOnlyForAdminChats` | telegram_bookkeeping_test.go:184 | `setMyCommands` scopes |
| `TestTelegramHandlerDeadlineLeavesRoomAfterTheUpstreamTimeout` | telegram_reply_test.go:120 | Handler deadline margin |
| `TestTelegramControlHandlersHaveAShortDeadline` | telegram_control_slots_test.go:182 | Control deadline |
| `TestTelegramChatOfANonAdminRunsAgentsWithoutAdminPrivilege` | telegram_agent_privilege_test.go:99 | `withoutAgentAdmin` on the chat path |
| `TestTelegramResearchRunsWithTheSendersPrivilege` | telegram_research_privilege_test.go:27 | Same for `/research` |
| `TestTelegramDeletesTheSecretOfARefusedCommand` | telegram_secret_refusal_test.go:11 | Secret commands deleted on refusal |
| `useTestTelegramAPI` | network_guard_test.go:15 | Swap `telegramAPIBase` |

Run one of them: [verify-gate, Quick reruns](../verify-gate/SKILL.md#quick-reruns-in-the-same-container)
with `-run '^TestTelegramConfirmedHFDeleteNamesTheModelForTheRoute$'`.
