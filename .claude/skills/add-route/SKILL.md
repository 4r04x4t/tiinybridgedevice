---
name: add-route
description: Add, rename or regate an HTTP route of tiiny-bridge (go-bridge/). Use when adding an endpoint under /router/, /v1/, /anthropic/, /ollama/, /manage/ or /i18n, a public route like /health, a new Host: subdomain (domains.go), when changing who may call a route (admin, client token, kiosk, LAN-only, public), or when a route answers 200 with an empty body, a bare 405 or an error that is not the OpenAI shape. Covers ServeHTTP order, isAdminRoute, kiosk paths, the body cap, SPEC.md, security matrix tests and callers. A new MCP tool is add-mcp-tool.
---

# Add or change a bridge route

Read [AGENTS.md](../../../AGENTS.md) first (invariants 2, 4, 5, 7, 12, 13). Code
style: [agile-clean-code](../../../skills/agile-clean-code/SKILL.md). The full
request order with line numbers and a worked example (`/router/info`) are in
[reference.md](reference.md). To list the usual places that name a route:

```sh
sh .claude/skills/add-route/where.sh /router/info
```

## 1. Order of checks (`ServeHTTP`, go-bridge/main.go)

The first step that answers wins. Functions are in `go-bridge/http_dispatch.go`
unless named otherwise.

1. `handlePublicHTTPRoute`: `/`, `/ui`, `/manifest.json`, `/sw.js`, `/i18n*`,
   `/cgi-bin/luci*`, `/health`. No token, no body cap, no path check.
2. `handleBridgeMetadataRoute`: `/router/about`,
   `POST /telegram/webhook`. Also before every gate.
3. `handleBridgePreAuthPolicy`: 400 `invalid_path` (`hasAmbiguousControlPath`),
   the `requestBodyCap` `http.MaxBytesReader` (4 MiB default, 1 MiB on the router) unless `isLargeUploadPath`, 403 `admin_lan_only`
   when `isAdminRoute` and the peer is not `isLANOrLoopback`, 403
   `kiosk_read_only` when a kiosk token asks for more than `kioskRequestAllowed`.
4. `handleBridgeAuthentication`: backoff, `checkBridgeAuth` (main.go), 401, 429.
5. `handleImmediateBridgeRoute`: `/stats`, `/stats/history`, `/metrics`
   (`handleBridgeStatsRoute`, any bridge token, quota-exempt), async Telegram
   inference, `/mcp`.
6. `acquireBridgeRouteSlot`: `longRunningRouteLimits` (main.go), else one of two
   admin slots for `/router/*` (503 `router_busy` after 10 s).
7. `handleSpecialBridgeRoute`: prefix routes (`/router/agents`, `/router/modeltest`,
   `/router/research`, `/router/local-session/`, `/v1/batch`, `/a2a/tasks`, ...).
8. `handleExactBridgeRoute`: exact maps `bridgeCoreRoutes`, `bridgeHFRoutes`.
9. `/webapp/` goes to `handleWebAppPortProxy` (router_admin.go).
10. `dispatchBridgeHTTPRoute`: local egress, cloud passthrough, LAN passthrough,
    `tryDispatchByHost` (domains.go), then `dispatchBridgeProtocolRoute` →
    `dispatchManagedBridgePath` → `dispatchModelProtocolRoute` (default `proxyOpenAI`).

## 2. Pick who may call it (SPEC.md section 3.2)

| Class | Decided by | Rule for a new route |
|---|---|---|
| public | steps 1-2 | Avoid. No body cap there: read with `io.LimitReader` (as `handleTelegramWebhook`). Never call the device or the network (see the comment in `handleHealth`). |
| client | `checkBridgeAuth` | Any bridge token: admin, `--client-tokens` / `BRIDGE_CLIENT_TOKENS`, or ephemeral. Open when no token is set (`bridgeAuthConfigured`). |
| admin | `isAdminRoute` (main.go) | Put it under `/router/`. Admin token (`isAdminRequest`), or any caller in open mode (no token configured), or a kiosk GET on a `kioskReadOnlyPaths` entry. Always only from loopback, RFC 1918, link-local or `100.64.0.0/10`. |
| kiosk | `kioskReadOnlyPaths` (kiosk.go) | Add the exact path only for a GET that has no side effect and returns no secret. Matching is exact: list each sub-path the kiosk needs, and add it to the SPEC.md Kiosk column. |

Admin-only parts of a client route check `b.callerIsAdmin(r)` (main.go). Never
compare tokens by hand. A new `isAdminRoute` rule needs a row in
`TestIsAdminRouteTable` (admin_route_path_test.go).

## 3. Add an exact `/router/` route (the usual case)

1. Handler next to its feature (for example router_admin.go):

```go
func (b *Bridge) handleRouterThing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
```

2. In http_dispatch.go: insert `routeThing` directly before `routeTime` in the
   `const` block, add `"/router/thing": routeThing` to `bridgeCoreRoutes`, and a
   `case routeThing:` in `handleCoreBridgeControlRoute`. `handleCoreBridgeRoute`
   picks the switch by value: up to `routeLogsReport` is primary, up to
   `routeTime` is control, the rest (HF kinds and `routeFactoryReset` onward) is
   maintenance. A constant whose case sits in another group's switch writes
   nothing: the route answers 200 with an empty body. HF routes use
   `bridgeHFRoutes` and `handleHFBridgeRoute`.
   Do not start the name with a prefix that `handleSpecialBridgeRoute` matches
   with a bare `HasPrefix` (`/router/agents`, `/router/modeltest`,
   `/router/research`, `/router/telegram/approvals`, `/router/local-session/`):
   that switch runs first and takes the request (`/router/agents-x` goes to
   `handleRouterAgents`).
3. Errors: every status >= 400 through `writeOpenAIError(w, status, type, code,
   msg)` (route_mode.go); 405 through `writeMethodNotAllowed(w, "GET, POST")`
   (router_admin.go), which sets `Allow`. `/anthropic/*` uses
   `writeAnthropicError`. Do not copy `handleRouterAbout` (bare 405, no body).
4. Body: decode `r.Body`; the body cap (`requestBodyCap`) is already on. A streamed upload needs
   `isLargeUploadPath` plus a row in `TestOnlyStreamedUploadPathsSkipTheBodyLimit`
   (auth_throttle_test.go) and [mips-router-budget](../mips-router-budget/SKILL.md).
   A stream or long job goes into `longRunningRouteLimits`, or it holds an admin slot.
5. An admin write is audited by `beginAdminAudit` (audit.go); add detail with
   `recordAudit(r, action, result, reason)` (audit.go). Host
   programs only through `routerExec` / `systemCommand`.

## 4. Other kinds of route

- **Prefix route** (`/router/x/<id>`): a case in `handleSpecialBridgeRoute`, and
  one sample path in the hand list of `adminRoutesUnderTest`
  (security_matrix_test.go). Exact map entries are picked up by that function on
  their own; prefix routes are not.
- **`/v1/*` handled by the bridge**: a case in `dispatchModelProtocolRoute` before
  `default`. It follows cloud route mode only if listed in `cloudAllowedPaths`
  (anthropic_adapter.go).
- **`/anthropic/*`**: `handleAnthropicRoute` gets the path without `/anthropic`.
- **`/mcp`**: add a tool, not a route: [add-mcp-tool](../add-mcp-tool/SKILL.md).
- **`/i18n`**: `serveHTTP` in i18n.go, public, GET only.
- **New `Host:` subdomain**: label in `hostLabelProtocols` and a case in
  `tryDispatchByHost` (domains.go); rows in `TestClassifyHostProtocol` and
  `TestHostBasedRouting` (main_test.go); the hosts line in
  `scripts/setup-direct-lan-pc.sh` and the table in
  `go-bridge/direct-pc-lan-and-domains.md`. The path twin is `managedHosts` in
  `dispatchManagedBridgePath`. Host dispatch runs after auth and the admin check
  reads only the path, so a host label never makes a route public or admin.
- **Never** add a route, Host label or `/webapp/` path that reaches OpenWebUI
  `:9891` (`handleWebAppPortProxy` refuses it; invariant 13). Never remove or
  rename `/router/hf/import*` or `/api/v1/models/import*` (invariant 2).

## 5. Tests ([go-bridge-tests](../go-bridge-tests/SKILL.md))

- Exact `/router/` route: `TestSecurityMatrixAdminRoutesRefuseEveryNonAdminCredential` covers it.
- Add the 405 / 400 cases to `TestAdminHandlersAnswerErrorsInTheOpenAIShape`
  (error_shape_test.go); it also checks the `Allow` header.
- Admin from the LAN gets in (the token must equal the bridge's `BridgeToken`):
  `bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})`, then
  `authTestRequest(bridge, http.MethodGet, path, "", "admin-token",
  lanTestRemoteAddr)`; or add the path to `TestSecurityMatrixAdminTokenFromLANIsAccepted`.
- Write route: add it to the list in `TestSecurityMatrixKioskTokenIsReadOnly`.

## 6. Callers

- WebUI: `api('/router/thing')`; see [webui-change](../webui-change/SKILL.md).
  Kiosk mode sends only GET/HEAD, so a kiosk panel needs a kiosk path.
- CLI: an entry in the tables of cli_commands.go (`cliStaticCommand(method,
  path, body)`) and a case in `cliCommandCases` (cli_coverage_test.go).
- Telegram: `b.tgLocalJSON(ctx, method, path, payload)` (telegram_local.go) serves
  the route in-process from `127.0.0.1` with the admin token;
  see [add-telegram-command](../add-telegram-command/SKILL.md).
- MCP tool: `newInternalRequest(method, path, body)` (main.go, peer
  `127.0.0.1:0`), `Authorization: Bearer` + `b.cfg.BridgeToken` when it is set,
  then `b.ServeHTTP(rec, req)`, as `executeMCPModelTest` (mcp_tool_handlers.go).
- Cloud bot: `tgcloud-bot/tgcloud/{endpoints,handlers}/*.js` call bridge
  routes over HTTPS with `callBridge(path, method, body)` (`tgcloud/lib/bridge.js`):
  `/router/telegram/command`, `/router/telegram/approvals`, `/health`,
  `/v1/models`, `/stats`, `/router/about`. Update them in the same change.
- A new flag or setting for the route: [add-setting](../add-setting/SKILL.md).

## 7. Docs and finish

- Add or edit the row in the SPEC.md section 3.2 table (`Route | Auth | Kiosk |
  Target / purpose`). No test checks it.
- `CHANGELOG.md` `[Unreleased]` for a user-facing route (AGENTS.md invariant 7).
- Run the gate with [verify-gate](../verify-gate/SKILL.md); commit with
  [commit-change](../commit-change/SKILL.md) only when asked.
