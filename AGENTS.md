# AGENTS.md — Coding LLM Token-Efficiency Rules

All coding agents (Antigravity, Codex CLI, Claude Code, OpenCode) working in this repository MUST follow these token-saving rules:

1. **Locate before reading**: Run `rg -n` / `grep -rn` first, then read only the relevant 50–150 line range. Never read whole files over ~200 lines unless required.
2. **Filter command output**: Cap stdout/stderr from builds, tests, `curl`, or container runs (`| head -n 40`, `| tail -n 40`, `| grep -E ...`). Never dump raw HTML, minified JS, or full pull logs into context.
3. **Batch parallel tool calls**: Group independent file reads, edits, and checks into a single turn to avoid re-sending conversation history across unnecessary round-trips.
4. **Surgical edits only**: Use targeted search-and-replace diffs; do not rewrite entire files or re-read files just edited.
5. **Concise responses**: Reference file paths and symbols rather than pasting large code blocks back into chat.
6. **Use `tiiny-bridge` guardrails**: When running against a local Tiiny device, enable `--max-output-tokens` and `--max-context-chars` and monitor `/stats` (see `skills/tiiny-token-budget/SKILL.md`).
