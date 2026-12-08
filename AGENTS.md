# AGENTS.md — Mandatory Rules & Playbook for Coding LLMs

Read this file **first** before running any command or editing any file in this repository. All instructions apply to every coding agent (Antigravity, Codex CLI, Claude Code, OpenCode, or local models running on Tiiny).

---

## 1. Repository Map (Do Not Scan Blindly)
Use this table to jump straight to the exact file you need:
- `go-bridge/main.go` — HTTP server, CLI flags, virtual `Host:` routing (`/v1/*`, `/anthropic/*`, `/ollama/*`, `/api/v1/*`, `/manage/*`), `/v1/responses` ↔ `/v1/chat/completions` adapter, `529` retry, streaming upload pass-through, `--tailscale-only`, `--offline`, `--local-domain`.
- `go-bridge/auth.go` — Thread-safe `AuthStore`, automatic token capture on `/manage/auth/*`, `POST /manage/auth/login`, and `--tiiny-password` startup auto-login.
- `go-bridge/webui.go` & `go-bridge/webui.html` — Embedded single-page WebUI (`GET /`, `GET /ui`, `/cgi-bin/luci` redirect).
- `go-bridge/router_admin.go` — OpenWrt `/router/info`, `/router/factory-reset`, `/router/upload-sysupgrade`, and `/router/upload-tplink`.
- `go-bridge/domains.go` — Table-driven `Host:`-based subdomain protocol dispatch (`openai.*`, `anthropic.*`, `ollama.*`, `auth.*`, `wifi.*`, `vault.*`, `connector.*`, `agents.*`, `p8800.*`).
- `go-bridge/tiinyos.go` — Transparent `httputil.ReverseProxy` (WebSocket + SSE) and TiinyOS desktop/`tiinyos-linux` relay (`--tiinyos-compat`: UDP `39217`, TCP `39218`/`80`/`5555`).
- `go-bridge/mcp.go` — Zero-dependency MCP (Model Context Protocol) JSON-RPC 2.0 server (`POST /mcp` and `--mcp-stdio` / `--mcp-url`).
- `go-bridge/watchdog.go` — Dual USB (`--device-ip`) + Wi-Fi (`--wifi-ip`) failover probing and `--pinned-model` watchdog (`start` / `unload_all` → `start`).
- `go-bridge/telegram.go` — Zero-dependency Telegram Bot (`polling` + `webhook` modes, `/status`, `/models`, `/usage`, `/load`, `/unload`, `/interrupt`, `/web`, `/ask`).
- `go-bridge/telegram_async.go` — Detached async inference delivery to Telegram (`X-Tiiny-Telegram-Chat-ID`).
- `tgcloud-bot/` — Telegram Serverless (`tgcloud`) bot handlers, `sdk/db` schema, and Mini App endpoints with default-deny whitelisting.
- `go-bridge/webtools.go` — Router-side `web_search` (DuckDuckGo Lite) and `web_fetch` (HTML-stripped, 6000-char cap) for `--web-tools`.
- `go-bridge/tokens.go` — `/stats` token counter and `--max-output-tokens` / `--max-context-chars` guardrails.
- `go-bridge/tiiny-bridge.openwrt` — OpenWrt `procd` service script.
- `go-bridge/build-openwrt-wr1043nd-v1.sh` — Automated OpenWrt 22.03.5 (`ath79/generic`) ImageBuilder script for TL-WR1043ND v1.
- `scripts/setup-direct-lan-pc.sh` — Linux workstation Direct PC-to-Router Ethernet & `/etc/hosts` local domain helper.
- `scripts/router-restore.sh` — Safe dry-run-by-default router restore helper (`factory-reset`, `stock-openwrt`, `tplink-stock`).
- `go-bridge/tiiny-bridge.service` — Linux `systemd` unit.
- `bridge.py` — Zero-dependency Python 3 reference prototype.
- `test_bridge.sh` — Live `curl` smoke tests.
- `codex-config.example.toml` — Codex CLI `~/.codex/config.toml` template.
- `SPEC.md`, `CHANGELOG.md`, `README.md`, `go-bridge/*.md` — English-only documentation.

---

## 2. Hard Token-Efficiency Rules (DO / DON'T)

### Rule 1: Locate Before Reading
- **DO:** Run `rg -n "funcName" go-bridge/` first, then read only the 50–150 lines around the match (`sed -n '120,220p' go-bridge/main.go`).
- **DON'T:** Read entire files over ~200 lines (`cat go-bridge/main.go`) when you only need one handler.

### Rule 2: Filter All Command Output
- **DO:** Cap every build, test, or `curl` command:
  - `... 2>&1 | tail -n 30`
  - `... 2>&1 | grep -E "error|FAIL|PASS"`
- **DON'T:** Print raw container pull progress, full HTML pages, or long logs into your context window.

### Rule 3: Batch Independent Tool Calls
- **DO:** Group independent file reads, edits, or checks into a **single turn**. Every extra turn re-sends the entire conversation history.
- **DON'T:** Read 4 files one-by-one across 4 separate turns.

### Rule 4: Surgical Edits Only
- **DO:** Use targeted search-and-replace diffs on the exact lines that change.
- **DON'T:** Rewrite whole files from scratch or re-read a file immediately after editing it.

### Rule 5: Concise Final Replies
- **DO:** State exact file paths, symbol names, and observed command results.
- **DON'T:** Paste large code blocks back into chat.

---

## 3. Mandatory Agile Clean Code Directive (NO Spaghetti Code)
Every coding LLM MUST follow `skills/agile-clean-code/SKILL.md` on every edit:
1. **Small, single-purpose functions (~30–50 lines max):** Split parsing, validation, retries, and HTTP writing into focused helpers.
2. **Shallow nesting & early returns:** Handle errors and edge cases upfront with guard clauses; keep nesting `<= 3` levels.
3. **Zero copy-paste duplication:** Reuse existing helpers (`callDevice`, `writeJSON`, `normalizeErrorBytes`, `applyTokenGuardrails`) or extract a shared helper.
4. **Table/map-driven variants:** Never pile up repetitive `if/else if` chains for routes, headers, or error codes.
5. **Agile incremental slices:** Make small, clean, verifiable changes; never mix unrelated refactors into a feature/fix diff.
6. **Self-documenting names + "why" comments:** Comment non-obvious invariants (e.g., why SSE clients omit `Client.Timeout`), not obvious syntax.

---

## 4. Non-Negotiable Architecture Invariants
Never violate these when modifying code:
1. **Zero external Go dependencies:** `go-bridge/go.mod` must remain stdlib-only. Do **not** add third-party packages (`go get`) unless explicitly asked.
2. **Preserve the native HuggingFace import facade:** Do not remove `/router/hf/import*` or transparent `/api/v1/models/import*` routing in `go-bridge/hf_import.go`; it is the supported way to escape store-only model downloads while retaining Tiiny authentication.
3. **No global `http.Client.Timeout` on streaming clients:** Only use `Transport.ResponseHeaderTimeout` (default `240s`). A global `Client.Timeout` kills long SSE streams.
4. **Never buffer large uploads in RAM:** `/v1/files` and `/manage/vault/*` must stream `r.Body` directly because target OpenWrt routers have limited RAM.
5. **Never break OpenAI error normalization:** All `>= 400` errors returned to clients must use `{"error": {"message", "type", "code"}}`.
6. **Keep all documentation in English:** Every `.md` file and service comment must be written in English.
7. **Keep `CHANGELOG.md` in Keep a Changelog 1.1.0 format:** Update `[Unreleased]` for every user-facing change.
8. **Never commit compiled binaries:** `go-bridge/tiiny-bridge` is gitignored; do not force-add it.
9. **Never hardcode secrets, API keys, tokens, or personal emails:** Pass all credentials via environment variables or CLI flags, and keep repo `user.email` set to `4r04x4t@users.noreply.github.com`.

---

## 5. Mandatory Verification Checklist Before Finishing
Run the relevant checks for the files you touched:
1. **If you edited `go-bridge/*.go`:**
   ```sh
   cd go-bridge && podman run --rm -v "$PWD:/src:Z" -w /src docker.io/library/golang:1.22-alpine \
     sh -c 'CGO_ENABLED=0 go build -ldflags="-s -w" -o tiiny-bridge .' 2>&1 | tail -n 20
   ./tiiny-bridge --help 2>&1 | head -n 15
   ```
   *(If `go` is installed locally, `CGO_ENABLED=0 go build -ldflags="-s -w" -o tiiny-bridge .` works directly.)*
2. **If you edited `bridge.py` or `test_bridge.sh`:**
   ```sh
   bash -n test_bridge.sh && python3 -m py_compile bridge.py
   ```
3. **If you edited `.md` or `.openwrt` files:**
   - Verify no broken relative links and confirm all prose is in English.
