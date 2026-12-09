# V-LM-3 — Full local Claude gateway

Source: `../../EXTENSION-PROPOSAL-VISION.md`, Part V.

## Goal

Ship a `claude-tiiny` launcher for `ANTHROPIC_BASE_URL=<bridge>/anthropic`.

## Definition of Done

- Launcher reuses the T-AG-1 Anthropic Messages adapter and needs zero cloud tokens.
- Subscription OAuth is rejected, and no credentials are written into the repository.
- Documentation states that routing Claude Code to non-Claude models is unsupported by Anthropic and depends on local tool-use quality.

## Test

Run `go test -count=1 -run 'TestClaudeTiinyLauncher|TestAnthropicMessagesAdapter' ./...`.
