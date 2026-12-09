Before delegating, switch to the cheapest available model with `/model haiku` (or the project's configured equivalent). Then use the `local_agent_task` MCP tool for the requested read, search, summary, draft, or analysis task. Pass the task and the smallest set of relevant project-relative paths.

Prefer the cheapest available local model. Do not edit files, run arbitrary shell commands, or expose `.env`, key, credential, or `.git` internals. If the local result includes a proposed patch, review it and show the patch; apply code only when the user explicitly asks.

Report `local_tokens` and `estimated_cloud_tokens_saved` from the MCP result when available.
