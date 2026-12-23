# add-setting reference: two settings traced line by line

Line numbers are from the commit this skill was written on. Re-check with
`sh .claude/skills/add-setting/trace.sh KEY flag json_field` before you rely on them.

## A. TIINY_MAX_CONTEXT_CHARS (int, passed as a flag, saved from the WebUI)

| Layer | Place | What is there |
|---|---|---|
| Config field | go-bridge/main.go:64 | `MaxContextChars int` |
| Flag + env | go-bridge/guardrail_change.go (`registerGuardrailFlags`) | `fs.IntVar(&cfg.MaxContextChars, "max-context-chars", envIntOr("TIINY_MAX_CONTEXT_CHARS", 0), ...)` |
| Init default | go-bridge/tiiny-bridge.openwrt:29 | `TIINY_MAX_CONTEXT_CHARS="48000"` |
| Init forward | go-bridge/tiiny-bridge.openwrt:67 | `--max-context-chars "${TIINY_MAX_CONTEXT_CHARS:-0}"` in `procd_set_param command` |
| systemd | go-bridge/tiiny-bridge.service:13-15 | set it in `/etc/tiiny-bridge.env`; local mode reads it from `local.env` |
| Save request | go-bridge/router_admin.go:908 | `MaxContextChars *int` in `routerSettingsRequest` |
| Save table | go-bridge/router_admin.go:931 | int row in `applyRouterSettings` -> `TIINY_MAX_CONTEXT_CHARS` |
| GET reply | go-bridge/router_admin.go:982 | `"max_context_chars"` in `writeRouterSettings` |
| Telegram /set | go-bridge/telegram.go:795 | `"max_context_chars": "TIINY_MAX_CONTEXT_CHARS"` |
| Other readers | go-bridge/main.go:778 (`handleHealth`), go-bridge/p_features.go:319 (`handleRouterConfigExport`) | value shown in `/health` and config export |
| WebUI | go-bridge/webui.html:770, :2352, :2368 | input `setMaxCtx`, load, save |
| Locale | go-bridge/locales/en.json:381, hu.json:379 | `webui.label.set_max_ctx` |
| Init test | go-bridge/settings_persist_test.go:14, :36 | in `persistedInitKeys` and in `viaFlag` |
| Settings test | go-bridge/router_settings_wifi_test.go:42, :62 | fixture line `TIINY_MAX_CONTEXT_CHARS="9000"`, `MaxContextChars: 9000` |
| Docs | docs/CONFIGURATION.md:42 | `--max-context-chars` / `TIINY_MAX_CONTEXT_CHARS` row |

Why the init test has `viaFlag`: the init script turns the key into a flag instead
of forwarding it as an env var, so the test looks for `--max-context-chars` instead of
`env "KEY=$KEY"` (settings_persist_test.go:41-46).

Saving works without an env forward because `applyInitScriptUpdates`
(router_admin.go:210) first rewrites the existing `TIINY_MAX_CONTEXT_CHARS=` line.
The "forwarded" check (`"$KEY"` in the script) only matters for a key that has no
`KEY=` line yet.

## B. TELEGRAM_ADMIN_USERS (comma list, env var, saved from the Telegram form)

| Layer | Place | What is there |
|---|---|---|
| Config field | go-bridge/main.go:82 | `TGAdminUsers string` |
| Flag + env | go-bridge/main.go:1387 | `flag.StringVar(&cfg.TGAdminUsers, "tg-admin-users", os.Getenv("TELEGRAM_ADMIN_USERS"), ...)` |
| Init default | go-bridge/tiiny-bridge.openwrt:37 | `TELEGRAM_ADMIN_USERS=""` (empty = all allowed users) |
| Init forward | go-bridge/tiiny-bridge.openwrt:104 | `[ -n "$TELEGRAM_ADMIN_USERS" ] && procd_append_param env "TELEGRAM_ADMIN_USERS=$TELEGRAM_ADMIN_USERS"` |
| systemd | go-bridge/tiiny-bridge.service:16 | set it in `/etc/tiiny-bridge.env` |
| Secret? | go-bridge/router_admin.go:122-135 | no; user IDs are not in `secretEnvKeys` |
| GET reply | go-bridge/router_admin.go:360 | `"admin_users": b.cfg.TGAdminUsers` |
| Save request | go-bridge/router_admin.go:376 | `AdminUsers *string` (absent = keep, `""` = clear) |
| Validate | go-bridge/telegram_admin.go:91 | `normalizeTelegramUserList`: digits only, at most 19 digits each, spaces removed |
| Save | go-bridge/router_admin.go:401 | `updates["TELEGRAM_ADMIN_USERS"] = admins` |
| Warn | go-bridge/telegram_admin.go:107, router_admin.go:438 | `telegramUsersMissingFrom` -> `admin_users_not_allowed` in the reply |
| Bad list | go-bridge/router_admin.go:396-398 | 400 `invalid_admin_users` via `writeOpenAIError` |
| WebUI | go-bridge/webui.html:604-606, :2541, :2572 | input `tgAdmins` with hint, load, save |
| Locale | go-bridge/locales/en.json:332, :393 | `webui.hint.tg_admins`, `webui.label.tg_admins` |
| Init test | go-bridge/settings_persist_test.go:17 | in `persistedInitKeys` |
| Save tests | go-bridge/telegram_settings_test.go:42, :74, :92 | save and clear, malformed list, WebUI field |
| Docs | docs/CONFIGURATION.md:60 | `--tg-admin-users` / `TELEGRAM_ADMIN_USERS` row |
| CHANGELOG | CHANGELOG.md:75 | `### Added` line naming flag, env var and JSON field |
| UPGRADING | docs/UPGRADING.md:89, :136 | how to set it; replace an old init script |

The list rule: keep the stored form normalized (no spaces), so the saved line is
exactly `TELEGRAM_ADMIN_USERS="7,9"` (telegram_settings_test.go:54). Reuse
`normalizeTelegramUserList` for any new list of Telegram user IDs instead of a
copy (AGENTS.md section 3, rule 3). Its error text names `admin_users`
(telegram_admin.go:101), so either pass the field name in (a small refactor) or
wrap the error at the call site, so the 400 names the new field.

## C. How a value reaches the init script

`persistInitEnvVars` (router_admin.go:171):
1. Splits keys: `secretEnvKeys` -> `persistSecretsEnvFile` (:144) writes
   `KEY="value"` lines, sorted, mode 0600, to `secretsEnvPath`.
2. Other keys -> `applyInitScriptUpdates` (:210). Values pass through
   `quoteEnvValue` (env_value.go), which escapes `"`, `$`, backquote and backslash;
   `checkEnvValues` refuses a line break before anything is written.
3. A key with no `KEY=` line and no `"$KEY"` in the script is returned as missing;
   the caller replies `persisted: false` with the note from :198.

`initScriptPath` and `secretsEnvPath` are variables (router_admin.go:139-142) so
tests point them at `t.TempDir()`; copy the pattern from `newSettingsBridge`
(router_settings_wifi_test.go:52) or `newTelegramSettingsBridge`
(telegram_settings_test.go:12). Never touch the host `/etc`.

## D. Past mistakes (docs/UPGRADING.md:136, CHANGELOG.md:196)

- New keys were saved but the older init script did not forward them, so they were
  lost on restart. Now a missing forward is reported as not saved.
- `--responses-mode "translate"` was a fixed argument, so a saved
  `TIINY_RESPONSES_MODE` had no effect. Now forwarded as env (openwrt:83) and pinned
  by settings_persist_test.go:56-58.
- `POST /router/settings` used to reset fields the request left out (docs/UPGRADING.md:125); the pointer
  fields and `TestRouterSettingsPostChangesOnlyTheFieldsItNames`
  (router_settings_wifi_test.go:68) prevent that.
