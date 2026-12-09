# Task Card: P7, P8, P9, P13, P15, N6, P-DEV

- **Goal:** Implement unified `/v1/models` (`owned_by`, 10s cache), `--fallback-chain` (`X-Tiiny-Served-By`), per-client RPM/TPD quotas (`429`), `POST /v1/rerank` + MCP `vault_search`, `/router/config/export|import`, HTTP security headers (`N6`), and `scripts/verify.sh` + CI (`P-DEV`).
- **Source:** `EXTENSION-PROPOSAL.md`, `EXTENSION-PROPOSAL-VISION.md#P-DEV`
- **Files:** `go-bridge/main.go`, `go-bridge/tokens.go`, `go-bridge/router_admin.go`, `go-bridge/mcp.go`, `scripts/verify.sh`, `.github/workflows/ci.yml`
- **Test Command:** `sh scripts/verify.sh`
