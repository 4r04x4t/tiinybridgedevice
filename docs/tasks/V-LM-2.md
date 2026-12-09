# V-LM-2 — Tiiny MCP delegation

Source: `../../EXTENSION-PROPOSAL-VISION.md`, Part V.

## Goal

Add `/tiiny-delegate` and `local_agent_task(task, paths)` for cheap read/search/summary/draft/analysis work.

## Definition of Done

- The project skill/command delegates read-heavy work to `local_*` and `local_agent_task`.
- `local_agent_task` runs the U1 bridge agent with the same read-only PC tool policy.
- Results include compact output, proposed patches, `local_tokens`, and `estimated_cloud_tokens_saved`.
- File edits occur only after the user asks the outer agent to apply them.

## Test

Run `go test -count=1 -run 'TestLocalAgentTask|TestMCP' ./...`.
