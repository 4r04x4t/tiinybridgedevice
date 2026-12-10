---
description: Delegate a read, search, summary or draft task to the local Tiiny model through the local_agent_task MCP tool (stdio MCP with --mcp-url only).
---

Switching models is the user's choice (`/model haiku` or the project's configured equivalent; only the user can run `/model`). Mention it once if the current model is expensive, but do not wait for it. Then use the `local_agent_task` MCP tool for the requested read, search, summary, draft, or analysis task. Pass the task and the smallest set of relevant project-relative paths.

`local_agent_task` works only when the `tiiny-bridge` MCP server runs over stdio with a bridge URL (`tiiny-bridge --mcp-stdio --mcp-url ...`, or `TIINY_MCP_URL`). Over HTTP, and over `--mcp-stdio` without `--mcp-url`, it refuses with "local_agent_task requires `tiiny-bridge --mcp-stdio --mcp-url ...`"; over HTTP with a client token it answers "permission_error: admin bridge token is required for MCP tool local_agent_task" instead. Both are the same case: do not retry, and do not look for or ask for the admin token. Over HTTP the other `local_*` tools and the `local-reader` agent do not reach the project either (they need the admin token and read only the bridge host's `TIINY_MCP_ROOT`). Read the needed files yourself (locate, then read a range), or ask the user to start the stdio server with `--mcp-url`.

Prefer the cheapest available local model. Do not edit files, run arbitrary shell commands, or expose `.env`, key, credential, or `.git` internals. If the local result includes a proposed patch, review it and show the patch; apply code only when the user explicitly asks.

Report `local_tokens` and `estimated_cloud_tokens_saved` from the MCP result when available.
