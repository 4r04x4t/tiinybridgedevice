# V-LM-1 — Tiiny local hook mode

Source: `../../EXTENSION-PROPOSAL-VISION.md`, Part V.

## Goal

Provide a Claude `UserPromptSubmit` hook that switches one project to Tiiny local mode without requiring a cloud token.

## Definition of Done

- `tiiny-bridge cli local-hook` consumes hook JSON from stdin and emits only the required block decision JSON.
- `.tiiny/local-mode` or `TIINY_LOCAL_MODE=1` enables the hook; absence emits no output.
- `POST /router/local-session/<session_id>` keeps bounded session memory and runs the local agent.
- PC tools are read-only, project-root constrained, and deny `..`, `.git`, `.env`, key files, and secret-bearing paths.
- Hook output writes `.tiiny/patches/*.diff` and `.tiiny/answers/*.md`; it never edits source files.
- Failure mode defaults to block, honors `TIINY_LOCAL_ON_FAIL=cloud`, and enforces `local on --for` expiry.
- `local-install` writes the Claude settings file; `local on|off` control project state.

## Test

Run `go test -count=1 -run 'TestLocalHook|TestLocalSessionTools' ./...`.
