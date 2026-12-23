---
name: add-setting
description: Add a new tiiny-bridge setting end to end - command-line flag, Config field, env var, OpenWrt init script, secrets.env, systemd unit, the save path (POST /router/settings, POST /router/telegram, Telegram /set), WebUI field, docs and the tests that pin them. Use when adding a new flag, a new TIINY_* / BRIDGE_* / TELEGRAM_* env var, a setting the WebUI or Telegram must save, a new secret or token, or when a saved setting is reported "not saved" or lost after a restart.
---

# Add a bridge setting (flag + env var)

Read [AGENTS.md](../../../AGENTS.md) first (invariants 7, 9, 12). Worked examples,
traced line by line: [reference.md](reference.md). Check your key in every layer:

```sh
sh .claude/skills/add-setting/trace.sh TIINY_MAX_CONTEXT_CHARS max-context-chars max_context_chars
sh .claude/skills/add-setting/trace.sh TELEGRAM_ADMIN_USERS tg-admin-users admin_users
```

Args: `ENV_KEY [flag-name] [json_field]` (flag name without the dashes). It prints
`ok` or `MISS` per layer. Expected `MISS` lines: a flag-passed int has no env read
or env forward; a plain setting is not in `secretEnvKeys`; a secret has no init
default line and often no init-test line (that test ranges over `secretEnvKeys`);
an older setting may lack CHANGELOG/UPGRADING lines and a JSON-field test (tests
set the `Config` field instead). Line numbers below are from the commit this skill
was written on; grep first.

## 1. Config field and flag (go-bridge/main.go)
- Add the field to `type Config struct` (main.go:29). Example: `MaxContextChars int` (:64),
  `TGAdminUsers string` (:82).
- Register the flag in `main()` (:1325), next to its neighbours. The env var is only
  the flag default, so a flag on the command line wins (docs/CONFIGURATION.md:3).
  Pick the form that matches the type:
  - string, empty default: `flag.StringVar(&cfg.TGAdminUsers, "tg-admin-users", os.Getenv("TELEGRAM_ADMIN_USERS"), "...")` (:1387)
  - string with default: `envOr("KEY", "def")` (helper at :1263), e.g. `--listen` (:1330)
  - bool: `os.Getenv("KEY") == "true"`, e.g. `--web-tools` (:1362)
  - int: `envIntOr("KEY", 0)` (go-bridge/hf_timeout.go), e.g. `--max-context-chars`
    in `registerGuardrailFlags` (go-bridge/guardrail_change.go). The init script passes
    that one as a flag, which wins; local mode and systemd set only the environment.
  - env only, no flag: `os.Getenv("KEY")` at the point of use, e.g.
    `TIINY_CLOUD_DAILY_TOKEN_BUDGET` (go-bridge/tokens.go:295), `TIINY_MCP_ROOT`
    (go-bridge/mcp_local_tools.go:159). No `Config` field; docs row has `—` as the
    flag (step 8); the test list is `forwardOnlyInitKeys` (step 7).
- Prefer an env fallback for a new setting: the systemd unit can only set env vars
  (step 4). 32-bit `int` rules for parsing: [mips-router-budget](../mips-router-budget/SKILL.md).

## 2. OpenWrt init script (go-bridge/tiiny-bridge.openwrt)
- Default line `KEY="value"  # comment` in the block below `PROG=` and above
  `SECRETS_FILE=` (:44). Example: `TIINY_MAX_CONTEXT_CHARS="48000"` (:29), `TELEGRAM_ADMIN_USERS=""` (:37).
- Forward it inside `start_service()`, one of two ways:
  - env: `[ -n "$KEY" ] && procd_append_param env "KEY=$KEY"` (:69-111, e.g. :104).
    An empty value is not forwarded, so empty means "binary default".
  - flag: add `--flag "${KEY:-0}" \` to `procd_set_param command` (:62-68, e.g. :67).
    Then add the key to `viaFlag` in the test (step 7).
- Never hard-code a value the WebUI can save as a fixed argument. A fixed
  `--responses-mode "translate"` once made the saved mode vanish on restart
  (docs/UPGRADING.md:136; guarded at settings_persist_test.go:56-58).

## 3. Secrets (/etc/tiiny-bridge/secrets.env)
- A secret key goes into `secretEnvKeys` (go-bridge/router_admin.go:122-135).
  `persistInitEnvVars` (:171) sends those keys to `secretsEnvPath` (:141) through
  `persistSecretsEnvFile` (:144, mode 0600) and the rest to the init script.
- A secret gets **no** default line in the init script. The script sources
  `$SECRETS_FILE` (:47-50) and forwards it with the env line (:90-111).
- Never return a secret value. `GET /router/settings` and `GET /router/telegram` are
  kiosk read paths (go-bridge/kiosk.go:17-18): reply with a `*_set` bool, like
  `client_tokens_set` in `writeRouterSettings` (router_admin.go:975) or `token_set`
  in `handleRouterTelegram` (:354). Config export (`handleRouterConfigExport`,
  go-bridge/p_features.go:302) also exports only `*_set` bools.
- Never add a secret to `tgSettings` (Telegram `/set`): its reply `telegram.setting_saved`
  echoes the value into the chat (go-bridge/telegram_set.go). Save secrets only
  through `POST /router/telegram`, `POST /router/settings` or the CLI.
- A new token checked against requests uses `subtle.ConstantTimeCompare`
  (e.g. `isAdminRequest`, go-bridge/main.go:329).
- Add the key to the "Secrets file" list in docs/UPGRADING.md (:140).
- Tests use fake values only (e.g. `"test-bot-token"`, settings_persist_test.go:79).

## 4. systemd unit (go-bridge/tiiny-bridge.service)
`ExecStart` passes only `--openai-upstream` and `--debug` (:13-15); settings come from
`EnvironmentFile=-/etc/tiiny-bridge.env` (:16). An env-backed setting needs no change
here. A flag without env fallback can only be set by editing `ExecStart`; say so in
the docs, or add the env fallback.

## 5. Save path (only if the WebUI, CLI or Telegram saves it)
- `POST /router/settings` -> `routeSettings` (go-bridge/http_dispatch.go:302) ->
  `handleRouterSettings` (router_admin.go:995):
  1. Add a **pointer** field to `routerSettingsRequest` (:905), so an absent field
     stays as it is (`MaxContextChars *int` at :908).
  2. Add a row to the int, string or bool table in `applyRouterSettings` (:923), e.g.
     `{req.MaxContextChars, &cfg.MaxContextChars, "TIINY_MAX_CONTEXT_CHARS"}` (:931).
  3. Add the field to the `GET` reply in `writeRouterSettings` (:975). Telegram
     `/settings` shows that reply too (go-bridge/telegram.go:756).
- `POST /router/telegram` -> `handleRouterTelegram` (:354): Telegram keys go into the
  `updates` map (:390). A list setting uses `*string` (`AdminUsers`, :376), is
  validated by `normalizeTelegramUserList` (go-bridge/telegram_admin.go:91) and is
  checked against the allow-list by `telegramUsersMissingFrom` (:107).
- Telegram `/set key value`: add the key with its parser (`tgSettingNumber`,
  `tgSettingSwitch` or `tgSettingText`) to `tgSettings` (go-bridge/telegram_set.go)
  **and** to the `/set` usage string in `tgCommandUsage` (go-bridge/telegram_commands.go);
  `TestTelegramSetUsageNamesEverySetting` pins this pair.
  Reply texts and the command menu: [add-telegram-command](../add-telegram-command/SKILL.md).
- Other callers of `persistInitEnvVars`: go-bridge/auth.go:164,
  go-bridge/https_dyndns.go:255, `persistPinnedModelInit` (router_admin.go:257).
- How "not saved" happens: `applyInitScriptUpdates` (:210) rewrites an existing
  `KEY=` line; a key without one is added before `SECRETS_FILE=` only if the script
  contains `"$KEY"`; otherwise `persistInitEnvVars` returns `false` and
  `init script does not forward KEY; update /etc/init.d/tiiny-bridge` (:198), sent as
  `"persisted": false, "persist_note": ...` (:1014-1025). So step 2 is required for
  every saved key, and owners with an old init script must replace it (step 8).

## 6. WebUI field
Follow [webui-change](../webui-change/SKILL.md). Existing patterns: `setMaxCtx`
(go-bridge/webui.html:770, read in `loadSettings`, sent in `saveSettings` :2362-2368)
and `tgAdmins` (:604-606, `loadTelegram` :2531, `saveTelegram` :2566-2572). Labels:
`webui.label.set_max_ctx`, `webui.label.tg_admins`, `webui.hint.tg_admins` in
go-bridge/locales/en.json and hu.json.

## 7. Tests that pin the layers
Writing rules: [go-bridge-tests](../go-bridge-tests/SKILL.md). Update these:
- go-bridge/settings_persist_test.go: a saved key into `persistedInitKeys` (:13-19);
  an env-only key nobody saves into `forwardOnlyInitKeys` (:24-27); a key passed as
  a flag into `viaFlag` (:36). `TestShippedInitScriptDefinesAndForwardsEverySetting`
  (:29) then checks the `KEY=` line, the forward, and every `secretEnvKeys` entry.
- go-bridge/router_settings_wifi_test.go: `/router/settings` fields need a line in
  the `settingsInitScript` fixture (:39) and in `newSettingsBridge` (:52); see
  `TestRouterSettingsPostChangesOnlyTheFieldsItNames` (:68) and
  `TestRouterSettingsPostCanStillSetZeroAndFalse` (:99).
- go-bridge/telegram_settings_test.go: `newTelegramSettingsBridge` (:12) copies the
  shipped init script; `savedInitLine` (:28) reads one saved line; list example
  `TestTelegramSettingsSaveTheAdminList` (:42); WebUI field `TestWebUIHasTheTelegramAdminField` (:92).
- go-bridge/settings_responses_mode_test.go: per-key save test on a copy of the
  shipped script (`useShippedInitScript` :13); copy it for a new saved key.
- go-bridge/service_unit_test.go:12 pins `ExecStart` (:21); run it if you edit the
  unit. go-bridge/main_test.go:1645 `TestExampleConfigsContainNoLiveSecrets` scans
  the init script and the unit for live secrets.
- Telegram `/set`: a case in `TestTelegramSetStoresOnlyValuesTheServiceCanRead`
  (go-bridge/telegram_settings_test.go).
- Run the gate with [verify-gate](../verify-gate/SKILL.md).

## 8. Docs
- docs/CONFIGURATION.md table `| Flag | Environment | Default | Purpose |`. Use
  `—` in the Flag column for an env-only key (grouped at the end, e.g. :81, :87)
  and `—` in the Environment column for a flag-only key (:42). The `none` row (:8)
  is the lone exception; do not copy it.
- CHANGELOG.md `[Unreleased]` (:8): `### Added` for a new setting, e.g. the admin list
  line (:75). Format of this line and the UPGRADING entry:
  [commit-change](../commit-change/SKILL.md).
- docs/UPGRADING.md "Settings saved from the WebUI" (:134): the router keeps its old
  `/etc/init.d/tiiny-bridge` after an upgrade
  (go-bridge/wr1043nd-v1-openwrt-22.03.5.md:126), so name the new key and tell the
  owner to replace it with the shipped `go-bridge/tiiny-bridge.openwrt`.
- Do not run anything on the router; installing the init script is the owner's job.
- Commit with [commit-change](../commit-change/SKILL.md) after [verify-gate](../verify-gate/SKILL.md).
