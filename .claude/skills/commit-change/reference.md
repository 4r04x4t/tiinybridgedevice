# commit-change reference

Counts are from `git log --format=%s -n 300` on main (2026-12-10). Recount with:
```sh
git log --format=%s -n 300 | sed -nE 's/^[a-z]+\(([^)]*)\).*/\1/p' | sort | uniq -c | sort -rn
```

## Scopes and the files behind them
Pick the scope of the area the change is about. Real examples:

| Scope (uses) | Example commit | Files it touched |
|---|---|---|
| `telegram` (34) | `d024497 fix(telegram): bridge alerts go only to admin chats` | `go-bridge/telegram.go`, `go-bridge/telegram_alert_recipients_test.go` |
| `webui` (30) | `9278be2 fix(webui): dialog buttons on the right again, ...` | `go-bridge/webui.html`, `go-bridge/locales/en.json`, `hu.json` |
| `agents` (22) | `4d57279 fix(agents): agent route errors use the OpenAI error shape` | `go-bridge/agent_*.go` and its test |
| `cli` (10) | `236e3dc fix(cli): codex-setup names a new file ...` | `go-bridge/cli.go`, `go-bridge/cli_commands.go`, tests |
| `build` (6) | `30b070d fix(build): print and document the work directory` | `go-bridge/build-openwrt-wr1043nd-v1.sh`, `scripts/test-build-script.sh` |
| `build` (test) | `22f1f34 test(build): CI runs the offline build-script test, ...` | `.github/workflows/ci.yml`, `scripts/test-build-script.sh` |
| `qr` | `3b15e39 fix(qr): use the 4-module quiet zone ...` | `go-bridge/qr.go`, `go-bridge/qr_vector_test.go` |
| `systemd` | `0db6e5e fix(systemd): stop hard-coding --responses-mode in the unit` | `go-bridge/tiiny-bridge.service`, `go-bridge/service_unit_test.go` |
| `webui` (docs) | `e9d42f5 docs(webui): record the guidance applied ...` | `go-bridge/webui-guidance.md` |
| none | `533f74e docs: firmware upgrade that keeps settings, ...` | `SPEC.md`, `go-bridge/wr1043nd-v1-openwrt-22.03.5.md` |

Other scopes used 3 times or more: `routing` 12, `responses` 12, `tasks` 12
(`docs(tasks)`), `router` 10, `mcp` 9, `auth` 9, `proxy` 8, `local` 8,
`changelog` 7 (`docs(changelog)`), `security` 6, `scripts` 6, `i18n` 5, `hf` 5,
`openwebui` 4, `anthropic` 4.

A fix and its regression test go in one `fix(...)` commit (as in `d024497`).
`test(...)` is for a commit that only adds or changes tests or test tooling.

## Subjects
- Task ID at the end in brackets:
  `fix(routing): count Anthropic prompt-cache tokens in the cloud budget (SW-1)`,
  `fix(openwebui): serialize sign-in and first-use credential rotation (R2)`.
- Several IDs: `docs(tasks): record the Telegram admin tier and its live check (T8, E-TG-8)`.
- No subject in the last 300 ends with a period.

## Body
Optional. 0 lines is common for a small fix. When present: what was wrong,
then what changed, plain sentences; about 89% of body lines (1207 of 1351)
are 72 columns or less.
`git log -1 --format=%B 30b070d` is a good model. Never put a token, password,
key, or exploit step in a message (IMPLEMENTATION-PROMPT.md section 6).

## STATUS.md in the same commit
`62a3792 fix(routing): ... (SW-1)` changed only the `Tests` cell of the SW-1 row
(new test names) next to the code. Row format and status values:
[integrate-branches/reference.md](../integrate-branches/reference.md).
The SHA goes in a later commit: `f2b9bb7`, `81b91f7`, `b51a05a`
(`docs(tasks): record <ID> revision`) each changed only the STATUS row.

## Checking a message
check-staged.sh runs the subject, period, length and trailer checks; read its
`FAIL:` lines.
