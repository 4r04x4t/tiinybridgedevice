Read [AGENTS.md](AGENTS.md) first and follow all rules, architecture invariants, and verification commands.

## Token-Saving Delegation (Tiiny MCP)
When the `tiiny-bridge` MCP server is connected, prefer `local_*` tools (`local_summarize_file`, `local_summarize_dir`, `local_grep_explain`, `local_log_digest`, `local_extract`, `local_draft`, `local_llm`) for reading large files, summarizing directories, and digesting long test/build logs so the main cloud model spends fewer tokens.


