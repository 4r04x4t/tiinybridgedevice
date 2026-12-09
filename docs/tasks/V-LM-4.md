# V-LM-4 — Local mode tests and docs

Source: `../../EXTENSION-PROPOSAL-VISION.md`, Part V.

## Goal

Lock down V-LM-1 behavior and document local-mode setup, privacy, limits, and unsupported paths.

## Definition of Done

- Tests cover block decision JSON, absent flags, long-answer files, bridge-down failure policies, secret/path rejection, and `--for` expiry.
- `go-bridge/local-mode.md` documents installation, toggles, limits, privacy, and V-LM-3's unsupported-by-Anthropic status.
- `skills/tiiny-client-setup` and `skills/tiiny-token-budget` include local mode.

## Test

Run `sh scripts/verify.sh 2>&1 | tail -n 40`.
