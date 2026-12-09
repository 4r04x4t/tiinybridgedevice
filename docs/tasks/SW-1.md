# SW-1 — Per-client route mode

## Goal

Allow each authenticated client to select `local`, `cloud`, or `auto` inference routing without forwarding client OAuth credentials to cloud providers.

## Files

- `go-bridge/route_mode.go`
- `go-bridge/anthropic_adapter.go`
- `go-bridge/main.go`
- `go-bridge/cli.go`
- `go-bridge/mcp.go`
- `go-bridge/telegram*.go`

## Definition of Done

- `/router/route` is admin-gated and every error uses the OpenAI error envelope.
- Cloud responses stream with flushes and no global client timeout.
- Non-streaming JSON usage is recorded.
- `X-Tiiny-Served-By` uses `local:<model>` or `cloud:<provider>`.
- `tiiny-auto` and model-prefix aliases resolve deterministically.
- Invalid route modes and durations fail in HTTP, MCP, and Telegram surfaces.
- Telegram requires confirmation before enabling cloud routing.

## Verification

Run focused route tests and the repository verification script after it is added.
