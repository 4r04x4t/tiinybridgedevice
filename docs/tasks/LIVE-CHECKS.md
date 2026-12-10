# Safe Live Hardware Checks

Use an owner-controlled bridge URL in `BRIDGE_URL` and read the admin token only from `TIINY_API_KEY`; do not put it on the command line. The list below covers the 25 rows currently marked `needs-hardware` in `STATUS.md`, plus one on-device measurement for `P-DEV` at the end. Every check is read-only or a short inference smoke test. Commands that would reset, flash, power off, stop Wi-Fi, or rewrite router state are intentionally omitted and require a separately reviewed hardware plan.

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

## W2 — Dashboard telemetry
- **Prerequisites:** Web browser and live bridge.
- **Check:** Open `$BRIDGE_URL/ui`; repeatedly call `curl -fsS "$BRIDGE_URL/health"` and `curl -fsS "$BRIDGE_URL/stats" "${AUTH[@]}"`.
- **Expected:** Dashboard values match API responses and remain bounded.
- **Rollback:** Close the tab.

## W3 — Playground
- **Prerequisites:** Two owner-approved test models.
- **Check:** In the WebUI Playground, send the same short prompt to each model and inspect token/latency display.
- **Expected:** Separate responses, no mixed history, no page errors.
- **Rollback:** Close the tab; no model/config changes are required.

## W8 — Onboarding wizard
- **Prerequisites:** A separately prepared test environment that has never run onboarding.
- **Check:** This cannot be safely induced on a configured router. Review a captured fresh-boot checklist and verify it contains only read-only health/config checks.
- **Expected:** A reviewed plan, not an improvised onboarding mutation.
- **Rollback:** Requires a separately reviewed hardware plan.

## T4 — Telegram formatting
- **Prerequisites:** Owner-approved Telegram chat.
- **Check:** Send a short harmless `/ask` prompt containing headings, code, and accented text.
- **Expected:** Complete UTF-16-safe formatting with no entity parse error.
- **Rollback:** None.

## T7 — Proactive alerts and schedules
- **Prerequisites:** Bot token and a test chat.
- **Check:** Run `curl -fsS "$BRIDGE_URL/health"` and wait for a naturally occurring status transition; verify one alert.
- **Expected:** One alert per incident, no retry storm.
- **Rollback:** None.

## T8 — Telegram role tiers
- **Prerequisites:** At least one owner/admin and one read-only test user.
- **Check:** From each account, call harmless read-only commands (`/status`, `/models`) and confirm role-limited commands are rejected.
- **Expected:** Read-only access remains read-only; administrative scope is not granted.
- **Rollback:** Restore the tested allowlist entry through the owner's normal Telegram-admin workflow.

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

## WF3 — Router AP management
- **Prerequisites:** Wi-Fi-capable OpenWrt hardware.
- **Check:** `curl -fsS "$BRIDGE_URL/router/wifi" "${AUTH[@]}"`.
- **Expected:** SSID/channel/client information is returned; no state is changed.
- **Rollback:** None.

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

## E-TG-8 — Telegram role tiers
- **Prerequisites:** Same two-user setup as T8.
- **Check:** Run only `/status`, `/models`, and one denied administrative request from the lower-tier user.
- **Expected:** Read-only commands work and administrative commands return permission errors.
- **Rollback:** Restore the test role in the owner's role configuration.

## H4 — `test_bridge.sh` live smoke suite
- **Prerequisites:** Owner-reviewed `test_bridge.sh` and live model.
- **Check:** `bash -n test_bridge.sh`; run its current read-only/short-inference commands after review.
- **Expected:** Health, model list, chat, and responses pass.
- **Rollback:** Stop running clients with Ctrl-C.

## N10 — Onboarding wizard
- **Prerequisites:** Fresh disposable test environment.
- **Check:** Observe the wizard with no mutations and compare its read-only steps to the documented onboarding plan.
- **Expected:** No destructive or credential-leaking step appears.
- **Rollback:** Requires a separately reviewed disposable-device plan.

## X-SCENARIOS — End-to-end scenario matrix
- **Prerequisites:** Owner-selected harmless scenarios and loaded models.
- **Check:** Run read-only `/stats`, `/health`, short chat, and MCP-read scenarios only; record pass/fail in a separate matrix.
- **Expected:** Selected safe scenarios complete without state changes.
- **Rollback:** Close clients and discard test output.

## L-TG-3 — Telegram actionable alerts
- **Prerequisites:** Test chat and a naturally occurring non-destructive alert.
- **Check:** Inspect the alert buttons and use only `Refresh`, `Models`, or `Logs`.
- **Expected:** Read-only actions return current data; no dangerous action is exposed without approval.
- **Rollback:** None.

## WF4 — Wi-Fi client list and signal
- **Prerequisites:** Live OpenWrt Wi-Fi.
- **Check:** `curl -fsS "$BRIDGE_URL/router/wifi" "${AUTH[@]}"`.
- **Expected:** Read-only client/signal data is returned.
- **Rollback:** None.

## WF7 — Wi-Fi scan UI
- **Prerequisites:** Live Wi-Fi and a browser.
- **Check:** Open `$BRIDGE_URL/ui`, select Network, and use the read-only scan view; separately call `GET /manage/wifi/sys/wifi/wifi_list`.
- **Expected:** Scan results are displayed without connecting or changing radio state.
- **Rollback:** Close the browser tab.

## P-DEV — On-device memory budget
- **Why:** The numbers in [BUDGET.md](BUDGET.md) were measured in the development container, not on the TL-WR1043ND. This check replaces them with real ones.
- **Prerequisites:** Bridge running on the router for at least 10 minutes, one small loaded model, and an owner SSH session to the router (read-only commands only).
- **Check (idle):** `curl -fsS "${BRIDGE_URL}/health" "${AUTH[@]}"` and note `free_ram_kb`; on the router run `grep -E 'VmRSS|VmHWM|Threads' /proc/$(pidof tiiny-bridge)/status` and `free`.
- **Check (load):** From the PC start five short streaming chat requests at the same time (`timeout 60s curl -N ... /v1/chat/completions` with `"stream":true`), and while they run repeat the two router commands. Repeat them once more one minute after the last stream ends.
- **Expected:** `VmRSS` stays below the `GOMEMLIMIT` set in the init script, `free_ram_kb` does not fall below about 3000, the bridge process ID is the same before and after (no OOM restart), and `Threads` returns to the idle value.
- **Record:** Add the idle, load and after-load values to the "Measured results" table in `BUDGET.md` in a new "On device" column.
- **Rollback:** None; observation only. Stop the client requests with Ctrl-C if the router becomes unresponsive.

## T8 / E-TG-8 — Telegram admin list (added with the admin tier)
- **Prerequisites:** Two Telegram accounts on the allow-list (`TELEGRAM_ALLOWED_USERS`), one of them also in `TELEGRAM_ADMIN_USERS`; bot restarted after the change.
- **Check:** From the non-admin account send `/help`, `/status` and `/logs error` in a private chat. From the admin account send `/logs error` in a private chat and again in a group that contains the bot.
- **Expected:** The non-admin gets normal replies to `/help` and `/status` and the admin-only notice for `/logs`. The admin gets the log lines in the private chat and the admin-only notice in the group.
- **Rollback:** Clear `TELEGRAM_ADMIN_USERS` and restart the bridge; every allowed user is an admin again.
