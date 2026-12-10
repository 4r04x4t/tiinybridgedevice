---
name: go-bridge-tests
description: Rules and real helpers for writing Go tests in go-bridge/ that pass the verify gate and the race detector. Use when adding or changing a *_test.go file, fixing a bug test-first, or when a test touches the network, host programs (uci, wifi, wg), admin or LAN-gated routes, state files, Telegram, locales (en.json, hu.json), OpenAI error replies, goroutines or timing (sleeps, deadlines, flaky tests).
---

# Go tests in go-bridge/

Read [AGENTS.md](../../../AGENTS.md) first. Code style follows
[agile-clean-code](../../../skills/agile-clean-code/SKILL.md). Tests are Go
stdlib only, `package main`, no extra modules (AGENTS.md invariants 1, 11).
Helper table with files and signatures: [reference.md](reference.md).

## What TestMain already does (go-bridge/testmain_test.go)

- Moves `bridgePrivateStateDir`, `openWebUICredDir`, `agentJobsDir`,
  `initScriptPath` and `secretsEnvPath` into one temp dir for the whole run.
- Installs the network guard on the bridge's transports (`dialOutbound`,
  `lookupOutbound`), on `http.DefaultTransport` and on `net.DefaultResolver`.
  Those may only reach loopback (`127.0.0.0/8`, `::1`, `localhost`); other
  host names and all DNS queries are refused. A blocked attempt fails the
  whole run, even if the test itself passed. The guard does not see a
  `net.Dialer` or `http.Transport` you build yourself, and it passes IP
  literals through lookup unchecked: never dial a non-loopback IP that way.
- Installs `systemCommandLog`: `systemCommand` and `systemLookPath` never
  start or find a host program. Device discovery probes only the
  addresses the test configured.

So: never add a real host name, a LAN address you expect to answer, or a
real program call. Use fakes.

## Rules

1. **Fakes on loopback.** Use `httptest.NewServer` for the device,
   upstreams and the Telegram API, and `t.Cleanup(server.Close)`. Point
   `Config` URLs at `server.URL`.
2. **Host programs.** `routerExec` (uci, wifi, wg, mtd, init scripts) is
   scripted with `stubRouterExec(t, reply)`; it returns a
   `*routerExecRecorder` with `lines()` and `ran(prefix)`. For code that calls
   `systemCommand` directly, use `captureSystemCommands(t)` to assert what was
   tried, or `useStubPrograms(t, dir)` to run stub scripts you wrote into
   `dir` (found by base name only). WireGuard: `stubWireGuard`.
3. **Bridges.** Prefer `newRouteTestBridge(t, Config{...})`: it gives the
   route state file a `t.TempDir()` path and points unset upstreams at
   `127.0.0.1:1`, which refuses at once. Other constructors are in
   reference.md.
4. **Admin and LAN-gated routes.** `httptest.NewRequest` alone comes from
   `192.0.2.1`, which the bridge treats as a public client. Use
   `lanTestRequest(method, target, body)` or
   `authTestRequest(bridge, method, path, body, token, remote)` with
   `lanTestRemoteAddr`. Code that serves its own routes in-process uses
   `newInternalRequest` (peer `internalRemoteAddr`, loopback); do not fake
   that peer in tests. Many deliberate auth failures from one address trip
   the auth backoff (`authFailureLimit` = 10); use a fresh remote per
   failure, as `securityMatrix.lanRemote` does.
5. **State files.** Never write to a real path. Swap the package variable
   to `t.TempDir()` and restore it in `t.Cleanup`, or use the existing
   helpers: `useIsolatedAgentJobs`, `useAgentStateDir`,
   `useTelegramDashboardState`, `useShippedInitScript`.
6. **Telegram.** `useTestTelegramAPI(t, server.URL)` swaps `telegramAPIBase`.
   Capture sends in the fake handler (see `alertRecorder` and
   `newAlertTestBridge`), or deliver texts on a buffered channel.
7. **Error replies.** Every status `>= 400` must be
   `{"error":{"message","type","code"}}` (written by `writeOpenAIError`,
   AGENTS.md invariant 5). Assert it with `assertOpenAIErrorBody(t, raw,
   wantCode)` (`""` still requires a non-empty code) or
   `assertOpenAIErrorReply(t, rec, status, code)` (`""` skips the code check,
   so pass the code or use `assertOpenAIErrorBody` to prove one is there).
   Exception: Anthropic-protocol replies (`/anthropic/*`,
   anthropic_adapter.go) use `writeAnthropicError`, which writes
   `{"type":"error","error":{"type","message"}}` with no `code`. Assert that
   shape, as anthropic_agent_chat_test.go does; do not change it to the
   OpenAI shape.
8. **Locales.** New user text goes into `go-bridge/locales/en.json`;
   `hu.json` is optional per key (falls back to English), except `webui.*`
   keys: `TestWebUIStaticTextsAreTranslated` needs each in hu.json ([webui-change](../webui-change/SKILL.md)).
   Existing tests already check the rules, so run them, do not copy them:
   `TestEmbeddedLocaleFilesFollowTheRules` (hu keys must exist in en,
   same placeholders, no `<` `>`), `TestCatalogKeysMatchGoSources`
   (every `telegram.*` / `web.*` key used in Go exists in en.json and every
   such en key is used), `TestWebUIKeysExistAndMatchInlineEnglish`. Rules:
   [docs/TRANSLATING.md](../../../docs/TRANSLATING.md).
9. **Globals and parallelism.** Helpers swap package variables, so no test
   in go-bridge/ calls `t.Parallel()`. Keep it that way. Every swap restores
   the old value in `t.Cleanup`.
10. **Race and timing.** The gate can run `go test -race` (`VERIFY_RACE=1`).
    Wait on channels or a `sync.WaitGroup`, or poll with
    `waitFor(t, what, condition)` (3 s deadline). Before the test ends, wait
    for its goroutines (`waitTelegramAsyncIdle`, `agentJobsRunning.Wait()`
    inside `useIsolatedAgentJobs`) so none outlives the fakes. Leave wide
    margins: a 150 ms gap between a delay and a deadline was flaky and was
    widened to 400 ms (`telegram_async_deadline_test.go`). Use a fixed
    clock where the code allows it (`limiter.now` in `auth_throttle_test.go`).
11. **Failing first.** For a bug: write the test, run it on the old code and
    see it fail for the right reason, then fix, then see it pass.
12. **Hygiene.** `gofmt` clean and `go vet` clean (the gate checks both).
    Placeholder tokens only, like `"test-admin-token"`; never a real
    credential. Files named `*_race_test.go` hold concurrency checks.

## Minimal example (compiles against the real helpers)

```go
package main

import (
	"net/http"
	"testing"
)

// An admin route refuses a LAN caller without the admin token with 401 in
// the OpenAI error shape, and lets the same caller in with the token.
func TestRouterInfoNeedsAdminToken(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})

	rec := authTestRequest(bridge, http.MethodGet, "/router/info", "", "", lanTestRemoteAddr)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "")

	rec = authTestRequest(bridge, http.MethodGet, "/router/info", "", "test-admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin token: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
```

A second example that drives a real handler with `stubRouterExec` is in
[reference.md](reference.md#example-a-handler-that-runs-router-commands).

## Run

- One test while you work: [verify-gate, Quick reruns in the same
  container](../verify-gate/SKILL.md#quick-reruns-in-the-same-container),
  with your test name as the `-run` regex. The host `go` may be newer than
  the gate's Go 1.22; the container result decides.
- The full gate (gofmt, vet, all tests, MIPS build, optional race run):
  see the [verify-gate skill](../verify-gate/SKILL.md). Do not repeat its
  container command here.
