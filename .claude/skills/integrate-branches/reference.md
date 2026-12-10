# Doc formats for integrated work

## CHANGELOG.md
Keep a Changelog 1.1.0 (AGENTS.md invariant 7). There is one `## [Unreleased]`
block, above the newest released `## [x.y.z] - <date>` heading. Its subsections, in order:
`### Added`, `### Changed`, `### Removed`, `### Fixed`, `### Security`.

The same `### Added` / `### Changed` headings also exist under the released
versions. Never edit by heading text alone. Find the lines inside `[Unreleased]`:
```sh
awk '/^## \[/{n++} n==1 && /^### /{print NR": "$0}' CHANGELOG.md
```
Insert the new bullet after the last `- **` bullet of the right subsection. Keep the
blank line before the next heading.

Line style: one line per change, a bold area label, then plain sentences:
```
- **Telegram bot:** An inline `/menu`, and Confirm / Cancel buttons before destructive commands.
```
Reuse an existing label. List the labels in use:
```sh
awk '/^## \[/{n++} n==1' CHANGELOG.md | grep -oE '^- \*\*[^*]+\*\*' | sort | uniq -c | sort -rn
```
Common ones: `Routing`, `Agents and MCP`, `Telegram bot`, `Telegram Serverless`,
`Models`, `WebUI`, `HuggingFace`, `Access control`, `Router admin`, `CLI`,
`Anthropic API`, `Responses API`, `Device link`, `Build and deployment`,
`Local mode (Claude Code)`, `Proxy`, `WireGuard`, `Development`, `Documentation`.

Which subsection:
- **Added:** a new feature, flag, endpoint or command.
- **Changed:** existing behaviour works differently.
- **Removed:** a feature is gone.
- **Fixed:** a bug fix with no security impact.
- **Security:** a fix that closes a hole or tightens access. Describe the effect,
  never an exploit or a credential (AGENTS.md invariant 12).

Internal-only changes (tests, refactors) need no line unless they change how a
developer works (for example `VERIFY_RACE=1` under `Development`).

## docs/UPGRADING.md
"Behaviour that changed on purpose in the unreleased version." The CHANGELOG
`[Unreleased]` block links to it. Top-level sections (`## `), check with:
```sh
awk '/^## /{print NR": "$0}' docs/UPGRADING.md
```
Current sections: Routing, Access control, Device discovery, Telegram bot, WebUI,
Replies, Credentials sent upstream, Router administration and model management,
Settings saved from the WebUI, Files on the router, Firmware image
(`build-openwrt-wr1043nd-v1.sh`), systemd unit, Local mode (Claude Code hook),
Removed. Add to the matching section; add a new `## ` section only for a new area.

Two entry shapes are used:
```
### Admin routes need the admin bridge token
<what changed, one short paragraph>

- **Do this:** set `BRIDGE_AUTH_TOKEN` and use it in the WebUI and the CLI.
```
```
- **Binary path:** the init script starts `/usr/bin/tiiny-bridge`. **Do this:** install the binary there.
```
Use `**Do this:**` only when the user must act. `- **If <situation>:** ...` is used
for advice that applies to some setups only. Plain bug fixes that need no action
belong in the CHANGELOG only.

## docs/tasks/STATUS.md
One row per ID. Columns:
`| ID | Title | Source | Status | Commit(s) | Tests | Live check needed | Notes |`
Status values: `todo`, `in-progress`, `done`, `blocked`, `needs-owner`,
`needs-hardware`.

For each ID a picked commit names (commit subjects carry the ID, e.g. `(SW-1)`):
- **Commit(s):** append the new short SHA on main in backticks, comma separated:
  `` `20c67aa`, `7ca6698` ``. Use the SHA on main, not the worktree SHA.
- **Tests:** real Go test names in backticks, or `scripts/verify.sh`.
- **Status:** `done` only when the code has a production caller and tests pass.
  Code that is built and tested but needs the device is `needs-hardware`, with the
  check in `docs/tasks/LIVE-CHECKS.md`.
- **Notes:** keep the old note. When correcting a row, add a dated note such as
  `Corrected 2026-12-10: ...` (see commit `4b868d6`).

Find a row: `grep -n '^| SW-1 |' docs/tasks/STATUS.md`.
Fixes without an ID need no STATUS change.
