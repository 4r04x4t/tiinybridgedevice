# AGENTS.md — Mandatory Rules & Playbook for Coding LLMs

Read this file **first** before running any command or editing any file in this repository. All instructions apply to every coding agent (Antigravity, Codex CLI, Claude Code, OpenCode, or local models running on Tiiny).

---

## 1. Repository Map (Do Not Scan Blindly)
Use this table to jump straight to the exact file you need:
- `go-bridge/main.go` — HTTP server, CLI flags, virtual `Host:` routing (`/v1/*`, `/anthropic/*`, `/ollama/*`, `/api/v1/*`, `/manage/*`), `/v1/responses` ↔ `/v1/chat/completions` adapter, `529` retry, streaming upload pass-through, `--tailscale-only`, `--offline`, `--local-domain`.
- `go-bridge/auth.go` — Thread-safe `AuthStore`, automatic token capture on `/manage/auth/*`, `POST /manage/auth/login`, and `--tiiny-password` startup auto-login.
- `go-bridge/webui.go` & `go-bridge/webui.html` — Embedded single-page WebUI (`GET /`, `GET /ui`, `/cgi-bin/luci` redirect).
- `go-bridge/webui-guidance.md` — Modern Web Guidance baseline checklist for `webui.html`.
- `go-bridge/cli.go` — Remote CLI client mode (`tiiny-bridge --cli` / `hf-upload`).
- `go-bridge/qr.go` — Pure-Go ISO/IEC 18004 QR Code SVG generator.
- `go-bridge/logbuf.go` — Ring-buffer log store and disconnect event classification.
- `go-bridge/hf_ollama.go` & `go-bridge/hf_import.go` — OpenWebUI/Ollama GGUF fallback and native HuggingFace import facade.
- `go-bridge/https_dyndns.go` — Self-signed TLS proxy and DuckDNS/dynv6 updater.
- `go-bridge/project_info.go` — Compile-time repository URL, version, static donation addresses, and `GET /router/about`.
- `go-bridge/discover.go` — Device discovery helpers.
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

### 3.1 Mandatory Modern Web Guidance for WebUI / Mini App Work
Before editing `go-bridge/webui.html`, any tgcloud Mini App HTML/CSS/JS, or other client-side web code, run the `modern-web-guidance` skill (installed via `npx modern-web-guidance@latest` or `pnpx modern-web-guidance@latest`), and keep [go-bridge/webui-guidance.md](go-bridge/webui-guidance.md) (the WebUI checklist to keep current) updated:
1. `npx -y modern-web-guidance@latest search "<2-5 word UI pattern>"`, one search per capability (e.g. `"confirm dialog"`, `"dark mode toggle"`, `"responsive data table"`, `"toast notification"`, `"server sent events"`).
2. `npx -y modern-web-guidance@latest retrieve "<id>[,<id>]"`, including the matching discipline guides (`html`, `css`, `js`, `forms`, `accessibility`, `performance`, `security`).
3. Apply the guidance within this repo's constraints, which win on conflict: a single embedded file with **no CDN, no npm build step, no external fonts** (routers run offline), a small total size (embedded in the MIPS binary), and the WebUI must keep working over plain HTTP on the LAN.
4. In the final report, list the guide IDs applied.
Do **not** use it for Go, shell, Python, or CI work.

---

## 4. Non-Negotiable Architecture Invariants
Never violate these when modifying code:
1. **Zero external Go dependencies:** `go-bridge/go.mod` must remain stdlib-only. Do **not** add third-party packages (`go get`) unless explicitly asked.
2. **Preserve the native HuggingFace import facade and Ollama HF-GGUF operational runtime:** Do not remove `/router/hf/import*` or transparent `/api/v1/models/import*` routing in `go-bridge/hf_import.go`, and do **not** remove the operational Ollama startup / `/webapp/9891/ollama/config/update` commands in `go-bridge/tiiny-discovery.md` or the `:9891` fallback in `go-bridge/hf_ollama.go`. They are intentionally preserved (without default credentials or RCE payloads) because they are required to download and run arbitrary HuggingFace GGUF models when `wa-openwebui-ollama` is unreachable.
3. **No global `http.Client.Timeout` on streaming clients:** Only use `Transport.ResponseHeaderTimeout` (default `240s`). A global `Client.Timeout` kills long SSE streams.
4. **Never buffer large uploads in RAM:** `/v1/files` and `/manage/vault/*` must stream `r.Body` directly because target OpenWrt routers have limited RAM.
5. **Never break OpenAI error normalization:** All `>= 400` errors returned to clients must use `{"error": {"message", "type", "code"}}`.
6. **Keep all documentation in English:** Every `.md` file and service comment must be written in English.
7. **Keep `CHANGELOG.md` in Keep a Changelog 1.1.0 format:** Update `[Unreleased]` for every user-facing change.
8. **Never commit compiled binaries:** `go-bridge/tiiny-bridge` is gitignored; do not force-add it.
9. **Never hardcode secrets, API keys, tokens, or personal emails:** Pass all credentials via environment variables or CLI flags, and keep repo `user.email` set to `4r04x4t@users.noreply.github.com`.
10. **Keep donation addresses as static compile-time constants:** `donationAddresses` in `go-bridge/project_info.go` must never be loaded from config, env, or remote input.
11. **Never use Python:** Do not write, generate, run, or depend on Python anywhere: not in the bridge, scripts, tests, CI, build steps, skills, tooling, or proposed pipelines (no `python3 -c`, no `.py` helpers, no `pip`). Use Go (stdlib), POSIX shell, or JavaScript only where it already exists (`tgcloud-bot/`). If a step seems to need Python (e.g. a third-party `.py` converter), stop and report it instead.
12. **Never leave a vulnerability in the repo, not even after the fact:** Do not commit, and do not leave behind in any later commit or in git history, (a) working credentials, API keys, tokens, private keys, or default/bootstrap logins; (b) step-by-step exploit instructions or ready-to-run exploit/RCE payloads against any system, including the Tiiny device and third-party software; (c) insecure-by-default code paths (open bind without auth, `==` token checks, missing CIDR/ADMIN gating, SSRF-open fetchers) shipped as the default. Device weaknesses found during research are reported to the vendor (coordinated disclosure) and referenced in docs by effect only — name the issue and its impact, never the exploit payload or the default password. Before every commit, scan the staged diff for secrets and exploit content (see Part K of `EXTENSION-PROPOSAL-VISION.md`); if found, remove it and, when it was ever committed, scrub it from history before the repo is shared. A fix is not done while a reproduction of the same hole still sits in the tree or the log.
13. **OpenWebUI is a private backend of the bridge only:** The Tiiny OpenWebUI/Ollama webapp (`:9891`) may be reached **only by the bridge itself** for HuggingFace model acquisition and inference (`/router/hf/ollama/*`, `hf.co/` routing on `/v1`). Never expose it to clients: no `/webapp/9891/...` passthrough, no "Open" links in the WebUI, no client configs pointing at it, no direct LAN/VPN/remote path. Clients use only the bridge APIs. The bridge manages the OpenWebUI admin credential itself (see Part R of `EXTENSION-PROPOSAL-VISION.md`).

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
2. **If you edited `test_bridge.sh`:**
   ```sh
   bash -n test_bridge.sh
   ```
3. **If you edited `.md` or `.openwrt` files:**
   - Verify no broken relative links and confirm all prose is in English.
