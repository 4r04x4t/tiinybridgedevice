# add-route reference

Line numbers were checked on main at commit fd018f7. They move; search for the
name first (`git grep -n 'func (b \*Bridge) handleRouterInfo' go-bridge/`).

## Request order in detail

| Step | Function (file:line) | Answers with |
|---|---|---|
| 0 | `ServeHTTP` (main.go:647) | `recoverHTTPPanic`, `applySecurityHeaders` (CSP only on `/` and `/ui`) |
| 1 | `handlePublicHTTPRoute` (http_dispatch.go:9) | WebUI, PWA files, `/i18n*`, luci redirect, `/health` |
| 1b | `setBridgeRequestID` (http_dispatch.go:29) | sets `X-Tiiny-Request-Id`; public routes in step 1 do not get one |
| 2 | `handleBridgeMetadataRoute` (http_dispatch.go:40) | `/router/about`, `POST /telegram/webhook` |
| 3 | `handleBridgePreAuthPolicy` (http_dispatch.go:68) | 400 `invalid_path`; body cap; 403 `admin_lan_only`; 403 `kiosk_read_only` |
| 4 | `handleBridgeAuthentication` (http_dispatch.go:93) | 429 `auth_throttled` (auth_limit.go:153); 401 via `rejectBridgeAuthentication`; 429 `rate_limit_exceeded` from `checkClientQuota` |
| 5 | `handleImmediateBridgeRoute` (http_dispatch.go:166) | `handleBridgeStatsRoute`: `/stats`, `/stats/history`, `/metrics` (any bridge token, quota-exempt via `isStatsReadPath`); `X-Tiiny-Telegram-Chat-ID` async inference; `/mcp` → `handleMCPHTTP` |
| 6 | `acquireBridgeRouteSlot` (http_dispatch.go:179) | 503 `stream_limit` / `pull_busy` (`writeLongRunningBusy`); 503 `router_busy` |
| 7 | `handleSpecialBridgeRoute` (http_dispatch.go:200) | prefix routes, mock inference, A2A |
| 8 | `handleExactBridgeRoute` (http_dispatch.go:336) | `bridgeCoreRoutes` (:279), `bridgeHFRoutes` (:313) |
| 9 | `handleWebAppPortProxy` (router_admin.go:1028, called at main.go:680) | `/webapp/<port>/*` |
| 10 | `dispatchBridgeHTTPRoute` (http_dispatch.go:476) | `enforceLocalEgress` (route_mode.go:517), `applyLocalRouteAndCloudPassthrough` (anthropic_adapter.go:102), `LanPassthrough`, `tryDispatchByHost` (domains.go:50), `dispatchBridgeProtocolRoute` (:499) |

Within step 10, `dispatchBridgeProtocolRoute` handles `GET /v1/models/<id>`,
`/api/v1/models/import*`, `/manage/auth/login`, `/manage/auth/*`, and hands
`/manage/*` to `dispatchManagedBridgePath` (:516, map `managedHosts`).
Everything else reaches `dispatchModelProtocolRoute` (:539): `/api/v1/*`,
`/device.json`, `/anthropic/*`, `/ollama/*`, `/v1/responses` in translate mode,
`/v1/chat/completions` with web tools, default `proxyOpenAI`.

## Auth helpers

- `checkBridgeAuth` (main.go:481): kiosk token → `kioskRequestAllowed`; no
  configured token → allowed (open mode); admin token → allowed; any
  `isAdminRoute` path → refused for every other token; then client tokens
  (`matchClientTokenInList`, spec parsed by `parseClientTokenLimits`,
  p_features.go:123) and ephemeral tokens (`matchEphemeralToken`).
- `isAdminRoute` (main.go:514): `/router/*` except `/router/about`,
  `isDeviceSystemPath` (main.go: `/api/v1/sys` in any spelling, on every
  route that forwards to the device, and `/webapp/5555`), any path with `/unload_all`.
- `isLANOrLoopback` (main.go:577): loopback, private, link-local, `100.64.0.0/10`.
  An empty or unparsable peer is not local.
- `isAdminRequest` (main.go:326) and `callerIsAdmin` (main.go:336).
- `kioskReadOnlyPaths` (kiosk.go:9), `kioskRequestAllowed` (kiosk.go:44),
  `writeKioskForbidden` (kiosk.go:60).
- Flags: `--bridge-token` (env `BRIDGE_AUTH_TOKEN`), `--client-tokens`
  (`BRIDGE_CLIENT_TOKENS`, `name=token[:rpm=N][:tpd=N]`), `--kiosk-token`
  (`BRIDGE_KIOSK_TOKEN`), all in main.go near line 1355.
- Route modes (`local`, `cloud`, `auto`; route_mode.go:17) are per client name.
  `local` sets `X-EGRESS: local`; `cloud` sends only `cloudAllowedPaths`
  (anthropic_adapter.go:28) upstream.

## Error helpers

- `writeOpenAIError` (route_mode.go:387): `{"error":{"message","type","code"}}`.
- `writeMethodNotAllowed` (router_admin.go:64): sets `Allow`, code
  `method_not_allowed`.
- `normalizeErrorBytes` (main.go:363): rewrites an upstream or legacy error body
  into the OpenAI shape. Use it for proxied bodies, not for new errors.
- `writeAnthropicError` (anthropic_adapter.go:451): Anthropic shape, `/anthropic/*` only.
- Legacy cases, do not copy: `handleRouterAbout` (project_info.go:24) writes a
  bare 405; `handleRouterDeviceSelect` (router_admin.go:326) builds its 400 by
  hand through `normalizeErrorBytes`.

## Limits

- Body cap: `http.MaxBytesReader(w, r.Body, b.requestBodyCap(r))` at http_dispatch.go:74; `requestBodyCap` is in body_limit.go (`--max-body-bytes`, cloud passthrough keeps 4 MiB).
  Exempt: `isLargeUploadPath` (http_dispatch.go:62) = `proxyLargeUploadPath`
  (proxy_pipeline.go:35: `/v1/files`, `/v1/audio/transcriptions`,
  `/v1/audio/translations`, `/manage/vault/`) plus the two firmware uploads.
- Admin slots: `adminSem` holds 2 (main.go:198); `acquireAdminSlot` waits 10 s
  (main.go:232).
- `longRunningRouteLimits` (main.go:1033): `/router/hf/ollama/pull` 1,
  `/router/logs/stream` 3, `/router/hf/import/events` 2.

## Tests that list routes

| Test (file) | What it holds | When to edit |
|---|---|---|
| `adminRoutesUnderTest` (security_matrix_test.go:91) | every key of both exact maps, plus a hand list of prefix and device paths | new prefix route or new `isAdminRoute` rule |
| `TestSecurityMatrixCoversTheAdminRoutes` | each listed path is `isAdminRoute`; at least 60 paths | never lower the 60 |
| `TestSecurityMatrixAdminRoutesRefuseEveryNonAdminCredential` | no token, client, ephemeral, kiosk write, public IPv4/IPv6 admin all refused | automatic |
| `TestSecurityMatrixAdminTokenFromLANIsAccepted` (:198) | four GET routes answer 200 | optional new row |
| `TestSecurityMatrixKioskTokenIsReadOnly` (:211) | kiosk writes and some reads refused, `/v1/models` and `/router/settings` allowed | write routes; kiosk reads |
| `TestIsAdminRouteTable` (admin_route_path_test.go:62) | `isAdminRoute` answers | new rule |
| `TestAdminHandlersAnswerErrorsInTheOpenAIShape` (error_shape_test.go:15) | handler, method, path, body, status; checks shape and `Allow` | every new handler |
| `TestOnlyStreamedUploadPathsSkipTheBodyLimit` (auth_throttle_test.go:75) | `isLargeUploadPath` answers | new streamed upload |
| `TestClassifyHostProtocol`, `TestHostBasedRouting` (main_test.go:300, :320) | host labels and where they proxy | new subdomain |
| `cliCommandCases` (cli_coverage_test.go:63) | CLI command → exact requests | new CLI command |

`TestAdminHandlersAnswerErrorsInTheOpenAIShape` calls the handler directly with
`serveHandler(handler, method, path, body)` (router_settings_wifi_test.go:33),
so it skips the gates and tests only the handler.

## Worked example: `GET /router/info`

1. Callers: the WebUI (`api('/router/info')`, go-bridge/webui.html:1456 and
   :2527) and Telegram (`b.tgLocalJSON(ctx, http.MethodGet, "/router/info", nil)`,
   telegram.go:637).
2. `ServeHTTP` (main.go:647): not public (step 1), not metadata (step 2).
3. `handleBridgePreAuthPolicy`: `isAdminRoute("/router/info")` is true, so a
   peer outside the LAN gets 403 `admin_lan_only` here, with or without a token
   (admin_lan_test.go:58). A kiosk GET passes: `/router/info` is in
   `kioskReadOnlyPaths` (kiosk.go:15). A kiosk POST gets 403 `kiosk_read_only`.
4. `checkBridgeAuth`: the admin token passes; a client or ephemeral token is
   refused (main.go:500) with 401. A request without any token gets 401 and
   does not count toward the backoff (`countsAsAuthFailure`,
   http_dispatch.go:142; auth_no_credential_test.go:14).
5. `acquireBridgeRouteSlot`: not long-running, so it takes one admin slot.
6. `handleExactBridgeRoute`: `bridgeCoreRoutes["/router/info"]` is `routeInfo`
   (http_dispatch.go:283); `routeInfo` is before `routeLogsReport`, so
   `handleCoreBridgePrimaryRoute` (:360) calls `handleRouterInfo`.
7. `handleRouterInfo` (router_admin.go:81): non-GET → `writeMethodNotAllowed(w,
   "GET")`; GET runs `uname`, `uptime`, `free`, `df`, `ip` through
   `runCmdTrimmed` → `routerExec`, and answers JSON with `writeJSON`.
8. Tests: 405 shape in error_shape_test.go:25; LAN admin 200 in
   security_matrix_test.go:200; refusals from the matrix via
   `adminRoutesUnderTest`; admin flag in admin_route_path_test.go:64.
9. Docs: SPEC.md:73 (`admin`, kiosk `/router/info`).
