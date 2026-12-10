# Tiiny Local Mode

Tiiny Local Mode lets a Claude `UserPromptSubmit` hook replace one prompt with a bridge-side local-model answer. The hook never edits project files directly.

## Install

```sh
export TIINY_API_KEY="<bridge-admin-token>"
tiiny-bridge --cli local-install
tiiny-bridge --cli local on
```

`local-install` merges the shipped hook into `.claude/settings.local.json`, installs the SessionStart reminder and status line, and adds `.tiiny/` to `.gitignore`.

## Controls

```sh
tiiny-bridge --cli local on
tiiny-bridge --cli local on --for 2h
tiiny-bridge --cli local off
tiiny-bridge --cli local-status
```

`TIINY_LOCAL_MODE=1` temporarily enables the hook without a state file. Expiry is stored in `.tiiny/local-mode`.

The hook and these commands look for `.tiiny/local-mode` in the current directory and then in each parent directory, and then from `CLAUDE_PROJECT_DIR` upwards. The directory that holds it is the project root, also for the read-only tools. So local mode stays on after the session changes into a subdirectory, and `local off` run in a subdirectory removes every state file found that way.

## Hook behavior

- `local-hook` reads the Claude hook JSON from stdin and posts the prompt to `/router/local-session/<session_id>`.
- The PC client executes only `read_file`, `list_dir`, `grep`, `git_diff`, and `git_log`.
- Each tool output is cut to 32 KiB (all the bridge keeps) and one turn sends at most 512 KiB of tool output; calls beyond that are not run and the model is told so.
- Tools are project-root constrained and reject traversal, `.git`, `.env`, credentials, keys, and common secret files.
- Responses over 9,000 characters are saved under `.tiiny/answers/`.
- Unified diffs are saved under `.tiiny/patches/`; apply one only after review with `git apply <file>`.
- The hook emits `hookEventName=UserPromptSubmit` with `suppressOriginalPrompt=true`; when disabled it emits no output.

## Failure and privacy

`TIINY_LOCAL_ON_FAIL` is `block` by default. Set it to `cloud` to emit no block and let the original Claude flow continue. The installed hook has a 300 s timeout; the hook gives up after 270 s in all (bridge turns and PC tools together) and then applies this policy, so Claude Code never kills it before it has decided. The hook requires `TIINY_API_KEY`; that token is read only from the environment. Session memory is bounded to 20 sessions, 24 messages, and 128 KiB per session.

Local mode has no Claude tool loop, may be slower, and has less reliable tool use and smaller effective context than cloud models. Local prompts and tool results stay off cloud providers, but the local model and bridge see their contents. Markdown rendering by the outer client is not guaranteed.

The full `claude-tiiny` Anthropic gateway is a separate V-LM-3 compatibility path; routing Claude Code to non-Claude models remains unsupported by Anthropic.

## Delegation

Use `.claude/commands/tiiny-delegate.md` or `local_agent_task(task, paths)` over `--mcp-stdio` for read-heavy summaries, searches, drafts, and analysis. The PC-side bridge process executes the five allowed read-only tools under the project root, reports `local_tokens` and `estimated_cloud_tokens_saved`, and saves any proposed patch under `.tiiny/patches/`. It never edits source files.
