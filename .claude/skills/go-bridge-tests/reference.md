# go-bridge test helpers (reference)

All helpers are in `package main` under `go-bridge/`. Paths below are
relative to `go-bridge/`. Grep before use: `rg -n 'func helperName' go-bridge/`.

## Guards installed by TestMain

| Name | File | What for |
|---|---|---|
| `TestMain(m *testing.M)` | testmain_test.go | Temp state dir, network guard, program log for the whole run |
| `installNetworkGuard(g *networkGuard)` | testmain_test.go | Routes `dialOutbound`, `lookupOutbound`, `http.DefaultTransport` and `net.DefaultResolver` through the guard |
| `loopbackTarget(address string) bool` | testmain_test.go | What the guard allows |
| `configuredDiscoveryCandidates` | testmain_test.go | Discovery probes only the configured device and Wi-Fi addresses |
| `testSystemCommands` | system_command_test.go | Run-wide `systemCommandLog`: no host program starts |
| `wireGuardDir` set to a path under `/dev/null` | router_exec_stub_test.go (`init`) | A test that forgets to redirect it cannot write keys |

## Program seams

| Name | File | What for |
|---|---|---|
| `systemCommand`, `systemLookPath` (vars) | router_admin.go | Only way admin code starts or finds programs |
| `routerExec` (var) | router_admin.go | Runs a command, returns combined output; goes through `systemCommand` |
| `routerWifiInstalled` (var) | router_admin.go | Whether the Wi-Fi tools exist |
| `stubRouterExec(t, reply func(line string) ([]byte, error)) *routerExecRecorder` | router_exec_stub_test.go | Scripted `routerExec`; `reply` nil returns empty output |
| `(*routerExecRecorder).lines() []string`, `.ran(prefix string) bool` | router_exec_stub_test.go | Assert the command lines |
| `stubWireGuard(t, reply) *routerExecRecorder` | router_exec_stub_test.go | Temp WireGuard dir, fixed placeholder key pair, all commands "installed" |
| `stubWifiInstalled(t, installed bool)` | router_settings_wifi_test.go | Swaps `routerWifiInstalled` |
| `captureSystemCommands(t) *systemCommandLog` | system_command_test.go | Own log; `Calls()` returns and clears the attempted command lines |
| `useStubPrograms(t, dir string) *systemCommandLog` | system_command_test.go | Executable files in `dir` run by base name; everything else stays unavailable |

## Bridges and requests

| Name | File | What for |
|---|---|---|
| `newBridge(cfg Config) (*Bridge, error)` | main.go | Production constructor |
| `newRouteTestBridge(t, cfg Config) *Bridge` | route_mode_test.go | Temp `routeStatePath`; unset upstreams go to `127.0.0.1:1`; `Timeout` 1 s |
| `setTestRouteMode(t, bridge, client, mode string)` | route_mode_test.go | Set a client's route mode |
| `newMockModelTestBridge(t) *Bridge` | mock_model_test.go | Bridge with `MockModel: true` |
| `newAlertTestBridge(t, allowed, admins string) (*Bridge, *alertRecorder)` | telegram_alert_recipients_test.go | Telegram fake that records chats and texts of `sendMessage` |
| `newFIMTestBridge`, `newResponsesReadTestBridge`, `newLocalRootTestBridge`, `newStructuredOutputTestBridge`, `newTelegramLocalBridge`, `newTelegramForwardBridge` | `*_test.go` (grep) | Feature-specific bridges |
| `newSecurityMatrix(t) *securityMatrix` | security_matrix_test.go | Every credential kind configured; `lanRemote()` gives a fresh LAN peer |
| `lanTestRequest(method, target string, body io.Reader) *http.Request` | admin_lan_test.go | Request from `lanTestRemoteAddr` (`192.168.1.50:40000`) |
| `authTestRequest(bridge *Bridge, method, path, body, token, remote string) *httptest.ResponseRecorder` | auth_throttle_test.go | Builds, sets `Bearer token` when non-empty, serves, returns the recorder |
| `newInternalRequest(method, target string, body io.Reader) *http.Request` | main.go | Production helper for in-process sub-requests; peer `internalRemoteAddr` (`127.0.0.1:0`) |
| `assertHandlerStatus(t, method, path, body string, want int, handler)` | router_admin_coverage_test.go | Call one handler directly and check the status |
| `serveHandler(handler http.HandlerFunc, method, path, body string) *httptest.ResponseRecorder` | router_settings_wifi_test.go | Call one handler directly and keep the recorder; skips the dispatch in http_dispatch.go and its gates (peer is httptest's `192.0.2.1`) |
| `requestLog` (`Add`, `Take`) | router_admin_coverage_test.go | Record what reached a fake device |

## State directories

| Name | File | What for |
|---|---|---|
| `useIsolatedAgentJobs(t) string` | agent_bounds_test.go | Temp `agentJobsDir`, empty job map; cleanup waits on `agentJobsRunning` |
| `useAgentStateDir(t) string` | agent_store_load_test.go | Temp `openWebUICredDir` (agents.json, saved credentials) |
| `useTelegramDashboardState(t) string` | telegram_dashboard_test.go | Temp `bridgePrivateStateDir`, empty dashboards |
| `useShippedInitScript(t) string` | settings_responses_mode_test.go | Copy of `tiiny-bridge.openwrt` in a temp dir; swaps `initScriptPath`, `secretsEnvPath` |

## Telegram and other outbound fakes

| Name | File | What for |
|---|---|---|
| `telegramAPIBase` (var) | telegram_status.go | Bot API base URL |
| `useTestTelegramAPI(t, baseURL string)` | network_guard_test.go | Swap `telegramAPIBase` for the test |
| `useTelegramClient(t, client *http.Client)` | telegram_media_test.go | Swap `newTelegramHTTPClient` |
| `useTestWebSearch(t, endpoint string)` | network_guard_test.go | Fake `web_search`; plain client because production refuses private addresses |
| `stubTelegramLocalAPI(t) *[]string` | telegram_local_test.go | Telegram admin commands hit a stub, not the real admin handlers |
| `resetTelegramAsyncSlots(t)`, `waitTelegramAsyncIdle(t)` | telegram_media_test.go | Fresh async job slots; wait until every detached job ended |
| `postAsyncTelegramJob(bridge, body string) *httptest.ResponseRecorder` | telegram_media_test.go | Chat request with `X-Tiiny-Telegram-Chat-ID: 7` |
| `captureLog(t) *lockedLog` | telegram_send_test.go | Capture `log` output |

## Assertions and waiting

| Name | File | What for |
|---|---|---|
| `writeOpenAIError(w, status int, errorType, code, message string)` | route_mode.go | Writes the OpenAI error object |
| `writeAnthropicError(w, status int, errType, msg string, retryAfterSec int)` | anthropic_adapter.go | `/anthropic/*` errors: `{"type":"error","error":{"type","message"}}`, no `code`; not the OpenAI shape |
| `assertOpenAIErrorBody(t, raw []byte, wantCode string)` | router_admin_coverage_test.go | Shape check; `""` accepts any non-empty code |
| `assertOpenAIErrorReply(t, rec, status int, code string)` | router_settings_wifi_test.go | Status, message and type; code only when `code != ""` |
| `assertOpenAIErrorShape(t, rec)` | auth_http_test.go | Shape only |
| `waitFor(t, what string, condition func() bool)` | telegram_forward_running_test.go | Poll every 2 ms, fail after 3 s |
| `(*alertRecorder).waitChats(t, want int) []int64` | telegram_alert_recipients_test.go | Waits up to 2 s, then a fixed 150 ms so an unwanted send can show up. Negative check only: do not copy that sleep into new waits; use `waitFor` or a channel |

## Locale checks (already in the suite)

| Test | File | Checks |
|---|---|---|
| `TestEmbeddedLocaleFilesFollowTheRules` | i18n_test.go | Via `localeProblems`: size limit, flat strings, no duplicate keys, lower-case dotted keys, no `<` `>`, no empty text, non-English keys exist in en.json, same placeholders |
| `TestCatalogKeysMatchGoSources` | telegram_i18n_test.go | `telegram.*` / `web.*` keys used in Go exist in en.json, and en.json keys of those groups are used |
| `TestWebUIKeysExistAndMatchInlineEnglish` | webui_i18n_test.go | `data-i18n` keys in webui.html exist and match the inline English |

## Example: a handler that runs router commands

Drives the real `handleRouterWifi` (router_admin.go). `stubRouterExec`
records what it ran, so no host program starts. Based on
router_settings_wifi_test.go.

```go
package main

import (
	"net/http"
	"testing"
)

func TestWifiOffRunsUCIAndWifiDown(t *testing.T) {
	stubWifiInstalled(t, true)
	commands := stubRouterExec(t, nil)
	bridge := newRouteTestBridge(t, Config{})

	rec := serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi",
		`{"enabled":false,"confirm":"WIFI_OFF"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !commands.ran("uci set wireless.radio0.disabled=1") || !commands.ran("wifi down") {
		t.Fatalf("commands = %q", commands.lines())
	}

	commands = stubRouterExec(t, nil)
	rec = serveHandler(bridge.handleRouterWifi, http.MethodPost, "/router/wifi", `{"enabled":false}`)
	assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "wifi_off_unconfirmed")
	if commands.ran("wifi") {
		t.Fatalf("an unconfirmed request changed the radio: %q", commands.lines())
	}
}
```

To test the LAN and admin gates as well, send the same request through
`authTestRequest(bridge, http.MethodPost, "/router/wifi", body, token,
lanTestRemoteAddr)` instead of `serveHandler`.
