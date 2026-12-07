---
name: tiiny-token-budget
description: Manage token usage, context-window limits, and output caps when running local LLMs on Tiiny through tiiny-bridge. Use to prevent over-context HTTP 500 errors and track token consumption.
---

# Tiiny Token Budget & Context Guardrails

## 1. Why Guardrails Matter on Tiiny
- Per `dev.tiiny.ai`, exceeding a local model's context window returns **HTTP `500`** (which many SDKs retry unnecessarily).
- Local NPU prefill and decode speeds make bloated prompts and uncapped outputs slow and wasteful.

## 2. Bridge Guardrail Flags
Configure these on `tiiny-bridge` (or in `tiiny-bridge.openwrt`):
- `--max-output-tokens 4096` (`TIINY_MAX_OUTPUT_TOKENS`): caps `max_tokens` / `max_output_tokens` on every request.
- `--max-context-chars 48000` (`TIINY_MAX_CONTEXT_CHARS`): preserves `system`/`developer` instructions and trims oldest conversation turns before forwarding when prompt size exceeds the budget.

## 3. Monitoring Token Consumption
- Query `GET http://<bridge-host>:11435/stats` for `requests_total`, `prompt_tokens`, `completion_tokens`, `total_tokens`, and `trimmed_requests`.
- In Telegram, send `/usage` to inspect live cumulative token usage.

## 4. Agent Best Practices
1. Keep `--web-tools` fetches bounded (built-in 6000-char cap per page).
2. Read only targeted line ranges instead of pasting entire files into prompts.
3. Prefer `/v1/chat/completions` or `/v1/responses` (`translate` mode) with explicit `max_tokens` when running automated loops.
