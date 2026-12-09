---
name: tiiny-token-budget
description: Explicit token-saving workflow for coding LLMs working in this repo AND runtime context/output guardrails for local Tiiny models (--max-output-tokens, --max-context-chars, /stats, /usage).
---

# Tiiny Token Budget & Context Guardrails

## Part A: For Coding LLMs Working on This Codebase
1. **Locate before reading:**
   ```sh
   rg -n "pattern" go-bridge/
   sed -n '100,180p' go-bridge/main.go
   ```
   Never read a 400+ line file in full when you only need one function.
2. **Filter command output:**
   Always pipe builds/tests/logs through `| tail -n 30` or `| grep -E "error|PASS|FAIL"`.
3. **Batch tool calls:**
   Read/edit independent files in parallel in the same turn instead of serial 1-file-per-turn round-trips.
4. **Never re-read files you just edited** unless a command failed or another tool modified them.

---

## Part B: For Local Models Running on Tiiny
### 1. Why Guardrails Are Mandatory on Tiiny
- Per `dev.tiiny.ai`, exceeding a Tiiny model's context window returns **HTTP `500`** (which many client SDKs retry blindly, wasting time and tokens).
- Uncapped generations on a local NPU can stall the queue and cause `240s` timeouts (`504`).

### 2. Recommended Bridge Flags
Set these in `go-bridge/tiiny-bridge.openwrt` or on the CLI:
```sh
--max-output-tokens 4096 \
--max-context-chars 48000
```
What they do (`go-bridge/tokens.go`):
- **`--max-output-tokens`**: Caps `max_tokens` (chat) and `max_output_tokens` (responses) on every request, and injects the cap if the client omitted it.
- **`--max-context-chars`**: Preserves `system` and `developer` messages at the front, then trims the oldest user/assistant/tool turns until the serialized `messages` payload fits under the character budget. Increments `trimmed_requests`.

### 3. Monitoring Live Consumption
- **HTTP:** `curl -s http://<bridge-host>:11435/stats | jq .`
  Returns `requests_total`, `prompt_tokens`, `completion_tokens`, `total_tokens`, `trimmed_requests`.
- **Telegram:** Send `/usage` to the bridge bot for an instant summary.

### 4. Web Tools Budget (`--web-tools`)
- `web_fetch` in `go-bridge/webtools.go` automatically strips `<script>/<style>/HTML` and caps extracted text at `6000` chars.
- `web_search` returns at most `6` DuckDuckGo Lite results (title + URL only).

### 5. `tiiny-token-saving` (Offloading Coding Agents to Local Models)
- Prefer MCP `local_*` tools (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm`) over pasting large files/logs into a cloud context.
- Track `local_tokens`, `cloud_tokens`, and `estimated_cloud_cost_saved_usd` via `GET /stats` (`TIINY_CLOUD_PRICE_PER_M` configurable).
- Run `coding-agent` in `/router/modeltest` before relying on a local model for tool-heavy agentic loops.

### 6. Tiiny Local Hook Budget
- Hook mode keeps PC access read-only and limits bridge session memory to 20 sessions, 24 messages, and 128 KiB per session.
- Long answers move to `.tiiny/answers/` after 9,000 characters; proposed patches move to `.tiiny/patches/`.
- Use `TIINY_LOCAL_ON_FAIL=block` (default) for strict zero-cloud behavior or `cloud` to let Claude continue when Tiiny is unavailable.
- Local hook inference contributes to `/stats`; report `local_tokens` and `estimated_cloud_tokens_saved` when summarizing delegated work.
