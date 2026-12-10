# Safe Live Hardware Checks

Use an owner-controlled bridge URL in `BRIDGE_URL` and read the admin token only from `TIINY_API_KEY`; do not put it on the command line. The list below covers the 19 rows currently marked `needs-hardware` in `STATUS.md`, plus on-device checks for `U3` (agent scheduler), `F7` (TiinyOS desktop), the Telegram Serverless roles, the PC runner (`U6` / `S-MCP-7`) and `hf.co/` models (`P1`), and one on-device measurement for `P-DEV` at the end. Every check is read-only, a short inference smoke test, or a test setting that its Rollback line undoes. Commands that would reset, flash, power off, stop Wi-Fi, or rewrite router state are intentionally omitted and require a separately reviewed hardware plan.

```sh
export BRIDGE_URL="http://tiiny-bridge.local:11435"
AUTH=(-H "Authorization: Bearer ${TIINY_API_KEY}")
```

## P11 — Health alerts to Telegram
- **Prerequisites:** Owner-approved bot token and one test chat ID.
- **Check:** `curl -fsS "${BRIDGE_URL}/health" "${AUTH[@]}"`; inspect Telegram after a naturally occurring recoverable degradation without inducing a fault.
- **Expected:** One concise alert and no storm of duplicate messages.
- **Rollback:** None; this is observation only.

## P12 — Request queue visibility
- **Prerequisites:** One small loaded model.
- **Check:** Run two short `timeout 20s curl ... /v1/chat/completions` calls concurrently, then inspect `curl -fsS "$BRIDGE_URL/stats" "${AUTH[@]}"`.
- **Expected:** Both complete or one waits; stats remain valid and no response is corrupted.
- **Rollback:** Let requests finish or stop the client with Ctrl-C; do not interrupt the model service.

## P16 — Compatibility smoke suite
- **Prerequisites:** Live Tiiny, bridge token, selected loaded model.
- **Check:** `bash -n test_bridge.sh`, then run the read-only/inference smoke commands in `test_bridge.sh` after owner review of its current contents.
- **Expected:** Health/models/chat/responses checks complete with normalized JSON.
- **Rollback:** Stop `curl` clients with Ctrl-C; no router state is changed.

## W3 — Playground
- **Prerequisites:** Two owner-approved test models.
- **Check:** In the WebUI Playground, send the same short prompt to each model and inspect token/latency display.
- **Expected:** Separate responses, no mixed history, no page errors.
- **Rollback:** Close the tab; no model/config changes are required.

## T7 — Proactive alerts and schedules
- **Prerequisites:** Bot token and a test chat.
- **Check:** Run `curl -fsS "$BRIDGE_URL/health"` and wait for a naturally occurring status transition; verify one alert.
- **Expected:** One alert per incident, no retry storm.
- **Rollback:** None.

## T8 / E-TG-8 — Telegram admin list
- **Prerequisites:** Two Telegram accounts on the allow-list (`TELEGRAM_ALLOWED_USERS`), one of them also in `TELEGRAM_ADMIN_USERS`; bot restarted after the change.
- **Check:** From the non-admin account send `/help`, `/status` and `/logs error` in a private chat. From the admin account send `/logs error` in a private chat and again in a group that contains the bot.
- **Expected:** The non-admin gets normal replies to `/help` and `/status` and the admin-only notice for `/logs`. The admin gets the log lines in the private chat and the admin-only notice in the group.
- **Rollback:** Clear `TELEGRAM_ADMIN_USERS` and restart the bridge; every allowed user is an admin again.

## G-AUTO-4 — 24-hour soak
- **Prerequisites:** Stable lab power and owner monitoring.
- **Check:** Sample `health`, `/stats`, `/metrics`, and `/router/info` on a 5-minute interval for 24 hours using a read-only monitoring script.
- **Expected:** No unbounded memory/log growth, reconnect loop, or process restart.
- **Rollback:** Stop the monitor only; no router state is changed.

## G-AUTO-5 — AC power-loss recovery
- **Prerequisites:** Separate approved power-failure test plan.
- **Check:** Read-only health before/after the externally reviewed exercise is the only command-side action: `curl -fsS "$BRIDGE_URL/health"`.
- **Expected:** The separately reviewed exercise restores normal health.
- **Rollback:** Requires a separately reviewed hardware plan; no action is prescribed here.

## G-AUTO-6 — USB hot-plug recovery
- **Prerequisites:** Separate approved USB hot-plug plan.
- **Check:** Before/after only: `curl -fsS "$BRIDGE_URL/health"` and inspect active transport.
- **Expected:** Failover/recovery is reported without process loss.
- **Rollback:** Requires a separately reviewed hardware plan; no physical action is prescribed here.

## G-AUTO-8 — Safe sysupgrade config preservation
- **Prerequisites:** Separate reviewed firmware plan and verified backup outside this guide.
- **Check:** Read-only comparison of `GET /router/info`, `GET /router/settings`, and saved checksums before/after the reviewed exercise.
- **Expected:** `/etc/tiiny-bridge` settings remain intact.
- **Rollback:** Requires the separately reviewed firmware plan; no flash command is given here.

## G-AUTO-12 — Safe rollback after bad config
- **Prerequisites:** Separate reviewed rollback drill.
- **Check:** Before any exercise, capture `GET /router/settings` and `GET /router/info`.
- **Expected:** A reviewed drill can restore the captured state without improvisation.
- **Rollback:** Requires a separately reviewed hardware plan; this guide intentionally gives no restore command.

## G-TEST — Pre-LAN hardware checklist
- **Prerequisites:** Isolated lab LAN.
- **Check:** `curl -fsS "$BRIDGE_URL/health" "${AUTH[@]}"`, `curl -fsS "$BRIDGE_URL/router/selftest" "${AUTH[@]}"`, and `bash -n test_bridge.sh`.
- **Expected:** All read-only checks pass before LAN exposure.
- **Rollback:** Stop the bridge temporarily through the owner's normal process manager workflow if a check fails.

## WF6 — Tiiny Wi-Fi management
- **Prerequisites:** Live Tiiny Wi-Fi service.
- **Check:** `curl -fsS "$BRIDGE_URL/manage/wifi/sys/wifi/connection_status" "${AUTH[@]}"` and `curl -fsS "$BRIDGE_URL/manage/wifi/sys/wifi/wifi_list" "${AUTH[@]}"`.
- **Expected:** Current status and scan results; no connect request is sent.
- **Rollback:** None.

## E-TG-7 — Telegram proactive alerts
- **Prerequisites:** Owner-approved Telegram setup.
- **Check:** Observe P11/T7 during a natural status transition and inspect one harmless `/status` reply.
- **Expected:** Alert is actionable and deduplicated.
- **Rollback:** None.

## H4 — `test_bridge.sh` live smoke suite
- **Prerequisites:** Owner-reviewed `test_bridge.sh` and live model.
- **Check:** `bash -n test_bridge.sh`; run its current read-only/short-inference commands after review.
- **Expected:** Health, model list, chat, and responses pass.
- **Rollback:** Stop running clients with Ctrl-C.

## X-SCENARIOS — End-to-end scenario matrix
- **Prerequisites:** Owner-selected harmless scenarios and loaded models.
- **Check:** Run read-only `/stats`, `/health`, short chat, and MCP-read scenarios only; record pass/fail in a separate matrix.
- **Expected:** Selected safe scenarios complete without state changes.
- **Rollback:** Close clients and discard test output.

## L-TG-3 — Telegram alerts
- **Prerequisites:** Test chat and a naturally occurring non-destructive alert.
- **Check:** Read the alert text. For details use only the `Refresh`, `Models` or `Logs` buttons of the pinned status message.
- **Expected:** The alert names the component or event once; the buttons return current data and no dangerous action is offered without approval.
- **Rollback:** None.

## WF7 — Wi-Fi scan UI
- **Prerequisites:** Live Wi-Fi and a browser.
- **Check:** Open `$BRIDGE_URL/ui`, select Network, and use the read-only scan view; separately call `GET /manage/wifi/sys/wifi/wifi_list`.
- **Expected:** Scan results are displayed without connecting or changing radio state.
- **Rollback:** Close the browser tab.

## U3 — Agent scheduler
- **Prerequisites:** A test install with a bot token, the shipped init script, and the scheduler turned on (`POST /router/settings` with `{"agent_scheduler":true}`, answering `persisted: true`).
- **Check:** Let the built-in `ops` agent's hourly run start and pause for approval. Take its job ID from the approval message or from `curl -fsS "$BRIDGE_URL/router/agents/runs" "${AUTH[@]}"`, then deny it with `curl -fsS -X POST "$BRIDGE_URL/router/agents/jobs/<id>/deny" "${AUTH[@]}"`. Read `GET /router/agents/runs` again.
- **Expected:** Exactly one "cancelled" message in each admin's private chat, none in other chats, and the run under `scheduled` with outcome `cancelled`. No second scheduled job started while the first one waited.
- **Rollback:** `POST /router/settings` with `{"agent_scheduler":false}`.

## F7 — TiinyOS desktop through the compatibility listeners
- **Prerequisites:** `--tiinyos-compat` on, the HTTP, discovery and upgrade relays (`TIINYOS_HTTP_ADDR`, `TIINYOS_DISCOVERY_ADDR`, `TIINYOS_UPGRADE_ADDR`) on the router's LAN address, the bridge logged in to the device, and the real TiinyOS desktop on a LAN PC that is not given the device password.
- **Check:** Start the desktop and let it discover the box; open the model list and send one short chat. From the same PC run `curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: api.tiiny' "http://<router-lan-ip>/api/v1/sys/storage/llm"` and the same with `-H 'Origin: http://example.invalid'` on a normal API path. Read `curl -fsS "$BRIDGE_URL/health" "${AUTH[@]}"`.
- **Expected:** The desktop finds the box at the router's address and lists and runs models with the bridge's device token. Both `curl` calls get the device's own refusal (`401` or `403`), not `200`, because the bridge adds no token to a system path or a cross-site request. The desktop keeps working after it has been open for several minutes (idle keep-alive connections do not block new ones).
- **Rollback:** Close the desktop; turn `--tiinyos-compat` off or put the relay addresses back on loopback.

## Telegram Serverless roles (`tgcloud-bot`)
- **Prerequisites:** A deployed test bot with two accounts in `allowed_users`: one admin (in `ALLOWED_USER_IDS` or role `admin`) and one with the default role `user`; `/setup` done from the admin's private chat.
- **Check:** From the user account send `/status`, `/help`, then `/logs`, `/model tiiny-agent` and `/research test` in a private chat, and press a Logs button if one is shown. From the admin account send `/logs` in a private chat and again in a group that contains the bot. In the Mini App, open Approvals as the user.
- **Expected:** The user gets normal replies to `/status` and `/help` and an admin-only refusal for the rest, also in the Mini App. The admin gets the logs in the private chat and a refusal in the group. Errors are short, with no full bridge reply in the chat.
- **Rollback:** Remove the test accounts from `allowed_users`.

## P-DEV — On-device memory budget
- **Why:** The numbers in [BUDGET.md](BUDGET.md) were measured in the development container, not on the TL-WR1043ND. This check replaces them with real ones.
- **Prerequisites:** Bridge running on the router for at least 10 minutes, one small loaded model, and an owner SSH session to the router (read-only commands only).
- **Check (idle):** `curl -fsS "${BRIDGE_URL}/health" "${AUTH[@]}"` and note `free_ram_kb`; on the router run `grep -E 'VmRSS|VmHWM|RssAnon|Threads' /proc/$(pidof tiiny-bridge)/status` and `free`.
- **Check (load):** From the PC start five short streaming chat requests at the same time (`timeout 60s curl -N ... /v1/chat/completions` with `"stream":true`), and while they run repeat the two router commands. Repeat them once more one minute after the last stream ends.
- **Check (CPU under traffic):** while a client polls `/v1/models` and the WebUI is open, run on the router `top -bn1 | sed -n 2p` and `awk '{print "utime="$14" stime="$15}' /proc/$(pidof tiiny-bridge)/stat` twice, 60 s apart.
- **Expected (CPU):** `%sys` stays below about 10% and `stime` grows slower than `utime` over the minute. 90% sys with stime far above utime means the Go runtime is scavenging pages (a too low `GOMEMLIMIT`, seen with 8 MiB on 2026-12-10); restore `GOMEMLIMIT=14MiB` and `GOGC=400` and restart.
- **Expected:** `RssAnon` stays below the `GOMEMLIMIT` set in the init script (`VmRSS` also counts the file-backed pages of the 9.3 MB binary, so it is not compared with the limit), `free_ram_kb` does not fall below about 3000, the bridge process ID is the same before and after (no OOM restart), and `Threads` returns to the idle value.
- **Record:** Add the idle, load and after-load values to the "Measured results" table in `BUDGET.md` in a new "On device" column.
- **Rollback:** None; observation only. Stop the client requests with Ctrl-C if the router becomes unresponsive.

## P10 / L4 — Usage routes need a token
- **Prerequisites:** A bridge with at least one token configured and a test client token exported as `TIINY_CLIENT_TOKEN` (not typed on the command line).
- **Check:** `curl -s -o /dev/null -w '%{http_code}\n' "${BRIDGE_URL}/metrics"`, then `curl -fsS "${BRIDGE_URL}/metrics" -H "Authorization: Bearer ${TIINY_CLIENT_TOKEN}" | head -n 5`; repeat both for `/stats`. If Prometheus scrapes the bridge, add `authorization: { credentials_file: <path> }` to its scrape job and check the target page.
- **Expected:** `401` without a token; Prometheus text (or `/stats` JSON) with the client token; the Prometheus target is `UP`. The client's `rpm=`/`tpd=` usage does not grow from these reads.
- **Rollback:** None; observation only. Remove the scrape-job change if Prometheus is not meant to scrape the bridge.

## L5 — Audit trail on flash (`TIINY_AUDIT_PERSIST=1`)
- **Prerequisites:** Owner approval to enable `TIINY_AUDIT_PERSIST=1` in `/etc/init.d/tiiny-bridge` and restart the bridge; an owner SSH session to the router (read-only commands only).
- **Check:** Make a few harmless admin changes (for example `POST /router/logs/level` with the current level), restart the bridge once, then run `ls -l /etc/tiiny-bridge/state/audit.jsonl*` on the router and `curl -fsS "${BRIDGE_URL}/router/audit" "${AUTH[@]}"`.
- **Expected:** `audit.jsonl` is mode `0600`; `audit.jsonl` and `audit.jsonl.1` together stay under 32 KiB; the records from before the restart, including the change that preceded it, are listed after it; no denials are in the file.
- **Rollback:** Remove `TIINY_AUDIT_PERSIST` from the init script or set it to `0`, restart the bridge, and delete `audit.jsonl` and `audit.jsonl.1` if the records are not wanted.

## U6 / S-MCP-7 — PC runner through the bridge's `/mcp`
- **Prerequisites:** Owner approval to set `BRIDGE_AUTH_TOKEN` (if not set) and `TIINY_EXT_MCP=lan` in `/etc/tiiny-bridge/secrets.env` and the shipped init script, then restart the bridge. A LAN PC with a fixed address and a runner config as in [pc-runner.md](../pc-runner.md) whose only commands are read-only (for example `git status` marked `safe`), `allow_from` set to the router's LAN IP and the runner token in a `0600` file. Claude Code on the PC with the bridge's `/mcp` added as an MCP server using the admin token from the environment.
- **Check:** Start `tiiny-bridge cli runner --config ~/.config/tiiny-bridge/runner.json` on the PC. Register it with the command from pc-runner.md (`ext-mcp-add pc http://<pc-ip>:<port>/mcp --network lan --timeout 60 --pin cmd_git_status:noapprove --token-file <runner token file>`, admin token from `BRIDGE_AUTH_TOKEN` in the environment). Run `tiiny-bridge --cli --url "$BRIDGE_URL" ext-mcp-list`. In Claude Code, list the bridge's tools and call `ext_pc__cmd_git_status`. Then read `curl -fsS "${BRIDGE_URL}/router/audit?class=all" "${AUTH[@]}"`, and from another LAN host try `curl -s -o /dev/null -w '%{http_code}\n' http://<pc-ip>:<port>/mcp`.
- **Expected:** `ext-mcp-list` shows the server without any token. Claude Code lists `ext_pc__cmd_git_status` and gets the `git status` output, wrapped as untrusted, followed by `exit: 0`; the runner's terminal logs one line (command id, `safe`, exit code, duration) without the output or the token. The audit trail has the `/router/ext-mcp` change naming `pc` and an `ext_mcp_call` record with the PC's address. The call from the other host is refused. A client (non-admin) token does not see the `ext_` tool.
- **Rollback:** `tiiny-bridge --cli --url "$BRIDGE_URL" ext-mcp-rm pc`, stop the runner with Ctrl-C, set `TIINY_EXT_MCP` back to `off` (or remove it) and restart the bridge; delete `external_mcp.json` and `external_mcp_tokens.json` from `/etc/tiiny-bridge/state` if no server is left.

## P1 — `hf.co/` models through the Anthropic API and MCP
- **Prerequisites:** OpenWebUI credentials in `secrets.env` (`openwebui_auth_ok: true` in `/health`), one small pulled `hf.co/` GGUF with tool support (`GET /router/hf/ollama/models`), its name exported as `HF_MODEL`, and one `hf.co/` name that is not pulled exported as `HF_MISSING`.
- **Check:** `timeout 120s curl -fsS "${BRIDGE_URL}/anthropic/v1/messages" "${AUTH[@]}" -H 'Content-Type: application/json' -H 'anthropic-version: 2023-06-01' -d "{\"model\":\"${HF_MODEL}\",\"max_tokens\":32,\"messages\":[{\"role\":\"user\",\"content\":\"Say hi\"}]}"`; the same with `"stream":true` and `-N`. From Claude Code (or any MCP client) on the bridge's `/mcp`, call `tiiny_list_models` and then `tiiny_chat` with `model` set to `HF_MODEL` and a short prompt. Optionally run Claude Code itself against `/anthropic` with `HF_MODEL` for one short prompt that offers tools.
- **Expected:** A normal Anthropic `message` reply (and a well-formed event stream), not OpenWebUI's `401`; `tiiny_list_models` lists `HF_MODEL`; `tiiny_chat` answers with text. A tool-using prompt either works or, for a GGUF without tool support, gets `400 invalid_request_error` naming the model and tool calling.
- **Rollback:** None; short inference only.

## P1 — `hf.co/` model that is not pulled
- **Prerequisites:** As above, with `HF_MISSING` exported.
- **Check:** `curl -s "${BRIDGE_URL}/v1/chat/completions" "${AUTH[@]}" -H 'Content-Type: application/json' -d "{\"model\":\"${HF_MISSING}\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}"`; the same model on `/anthropic/v1/messages` (with `max_tokens` and `anthropic-version`) and through MCP `tiiny_chat`. Then `curl -s -D - -o /dev/null "${BRIDGE_URL}/v1/models" "${AUTH[@]}" | grep -i x-tiiny-openwebui-error`.
- **Expected:** `404` with code `model_not_found` and a message that names `hf-pull` / `POST /router/hf/ollama/pull` (Anthropic error shape on `/anthropic/*`; the MCP tool returns the same message as an error). Nothing is pulled. With a working sign-in, `/v1/models` carries no `X-Tiiny-OpenWebUI-Error` header.
- **Rollback:** None; nothing changes.
