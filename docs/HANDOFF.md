# Handoff: continuing tiiny-bridge elsewhere

State as of 2026-12-11, `main` at the commit that adds this file, release **v0.3.1** (2026-12-10). This page is for a person or a coding agent that picks the project up on another machine or in a new session. Section 9 has step-by-step recipes; section 10 is a ready-to-paste prompt.

## 1. What the project is

tiiny-bridge is a stdlib-only Go 1.22 gateway (`go-bridge/`, package `main`, about 130 source files, 330 test files) in front of a **Tiiny AI Pocket Lab** device. It runs on a TP-Link TL-WR1043ND v1 with OpenWrt 22.03.5 (MIPS 32-bit big-endian soft-float, 400 MHz, 24.9 MB RAM, 8 MB flash), on a Raspberry Pi or x86-64 host, or on a PC. It gives the whole LAN one address with tokens, OpenAI and Anthropic routes, `hf.co/` models through the Tiiny's OpenWebUI/Ollama, an MCP server with external MCP servers and a PC runner behind it, a Telegram bot, a WebUI, agents with scheduling, routing to the cloud, audit and usage statistics. What it adds over the bare Tiiny: docs/with-and-without-bridge.md.

Start reading here: README.md → AGENTS.md (binding rules and the repository map) → SPEC.md → CHANGELOG.md `[0.3.1]` and `[0.3.0]` → docs/field-notes.md (what live use taught) → this file.

## 2. Owner rules (binding)

From AGENTS.md, IMPLEMENTATION-PROMPT.md and the owner's instructions in the sessions:

- **Interpreter policy**: follow AGENTS.md invariant 11 everywhere, including edit helpers. Use Go (stdlib), POSIX shell/bash, or JavaScript only in `tgcloud-bot/` (and node for throwaway edit helpers outside the repo).
- **No secrets** (tokens, passwords, Wi-Fi keys, private keys, the OpenWebUI factory credential) in code, tests, docs, logs, commit messages or chat. Never guess credentials or sign in to someone else's account with made-up values.
- **Commits**: Conventional Commits, one concern each, identity `4r04x4t <4r04x4t@users.noreply.github.com>`, **no `Co-authored-by` or other trailer lines**, only after `scripts/verify.sh` printed `VERIFY OK` with exit status 0. Stage files by name; never commit the untracked `HANDOFF-PROMPT*.md` files in the repo root (they are old agent prompts).
- **Push / release only when the owner asks** (they did for 0.3.0 and 0.3.1). Never force-push or rewrite history.
- **Owner-authored files, do not edit**: AGENTS.md, EXTENSION-PROPOSAL*.md, IMPLEMENTATION-PROMPT.md, CLAUDE.md.
- **WebUI changes**: run the modern-web-guidance skill first (`pnpx modern-web-guidance@latest`), single embedded file, no CDN, CSP with script hashes, Classic and Pastel Night themes, every label in `go-bridge/locales/en.json` and `hu.json` (the `.claude/skills/webui-change` skill has the checklist).
- **OpenWebUI on the Tiiny is a private back end** reachable only by the bridge; the bridge owns its credential.
- **Router**: no shell on the router for agents' features (the bridge never executes commands there; the PC runner is excluded from the MIPS build). Router changes such as flashing are done by the owner or with the owner's explicit go-ahead.
- **Claude Code gateway use with non-Claude models** is unsupported by Anthropic and must be documented as such; never proxy claude.ai subscription OAuth logins.
- **Language**: reply to the owner in Hungarian; code, docs and commits in English (docs may carry a short Hungarian quick start).
- **How the owner wants work done**: act when you have the access (e.g. delete a model yourself instead of writing a five-step guide); be brief; say plainly what failed. MCP is a supplement; the main use is the bridge's OpenAI/Anthropic routes.

## 3. How to work in this repo

- **Gate**: `sh .claude/skills/verify-gate/gate.sh <log>` (wraps `scripts/verify.sh`; prints PASS/FAIL and a digest). Stages: interpreter-policy check, secret scan and self-test, shell syntax, build-script and install-script tests, gofmt / vet / tests with coverage / MIPS build and the runner-symbol and PC-only-symbol checks (podman `golang:1.22-alpine`, `--no-hosts`), 32-bit (`GOARCH=386`) vet and tests, cross-build of arm64/armv7/armv6/mipsle, optional race detector with `VERIFY_RACE=1`.
- **MIPS tests under qemu**: `SKIP_REGEX= sh .claude/skills/mips-router-budget/qemu-test.sh` (golang:1.22-bookworm + qemu-user). Run it before every router release.
- **Project skills** in `.claude/skills/` (Claude Code loads them): tiiny-token-saver, verify-gate, commit-change, integrate-branches, go-bridge-tests, mips-router-budget, webui-change, add-setting, add-route, add-telegram-command, add-mcp-tool. Older generic skills are in `skills/`.
- **Test rules**: no network (TestMain guard), no host programs (systemCommand/routerExec seams, `useStubPrograms`), admin routes via `lanTestRequest`/`authTestRequest`, state in temp dirs, HOME redirected; PC-only code and its tests carry `//go:build !mips && !mipsle`.
- **Parallel work**: one git worktree per batch under `~/copilot-worktrees/tiinylocalbridge/`, cherry-pick onto `main`, gate, remove the worktree. `/tmp` is a 12 GB RAM tmpfs shared by all agents: keep scratch copies small, never copy `.git` or `go-bridge/openwrt-build`.

## 4. Building and releasing

- **Router image**: `go-bridge/build-openwrt-wr1043nd-v1.sh` (OpenWrt ImageBuilder 22.03.5 ath79). The releases are built with `KEEP_WIFI=0 GO_BUILD=host WORK_DIR=<dir>` inside `golang:1.22-bookworm` (the ImageBuilder needs its host tools; the script itself needs no interpreter from us). Image about 6.5 MB, 1.6 MB left for the overlay. The script checks the size against the 8,192,000-byte partition.
- **Release binaries** (all `CGO_ENABLED=0 -trimpath -ldflags="-s -w"`, MIPS with `-gcflags=-l` for the main package only, never `all=-l`): `tiiny-bridge-linux-amd64`, `-arm64`, `-armv7` (GOARM=7), `-armv6` (GOARM=6), `-mips-softfloat`, `-mipsle-softfloat`, plus `SHA256SUMS`.
- **Release steps**: bump `bridgeVersion` in `go-bridge/project_info.go`, cut the CHANGELOG section and compare links, gate with `VERIFY_RACE=1`, qemu run, build image and binaries, flash and check live (section 5), push `main`, `git tag -a vX.Y.Z`, `gh release create` with the assets and the CHANGELOG section as notes.

## 5. The deployed router (owner's lab)

- TL-WR1043ND v1, LAN `192.168.1.1`, bridge on `:11435` (all interfaces), runs **0.3.1** (image without Wi-Fi drivers). SSH as root works **only on the LAN side** (dropbear bound to `lan`). Root has no password, so never open SSH to the WAN side.
- The image has **no firewall** (fw4/nftables left out to save RAM). The bridge port is reachable from the WAN side on purpose (the owner wants to use it from the home network), protected by the bridge token; admin routes accept only private source addresses.
- **WAN**: on 2026-12-11 the home router assigned `192.168.8.191`; the owner wants all further development access over WAN. The WebUI worked there and Telegram polling reached the owner. The address is DHCP-assigned and can change.
- **Bridge unavailable**: after a read-only native model-store request timed out, the router remained pingable but the bridge stopped answering. The cause is not established; the latest WAN `/health` check still failed. The owner was asked to power-cycle the router. Do not repeat the model-store request blindly or expose LAN-only SSH on WAN.
- **Local changes not deployed**: Telegram model listing, Hugging Face import and management, chat options, log and Vault management, native model download and deletion, and benchmark reporting were committed after 0.3.1. They have not been installed or tested on the router. Do not flash without the owner's explicit request; verify firmware fit before any deployment.
- **Secrets on the router**: `/etc/tiiny-bridge/secrets.env` (mode 0600) holds `TIINY_API_KEY`, `TIINY_PASSWORD`, `BRIDGE_AUTH_TOKEN`, `OPENWEBUI_EMAIL`, `OPENWEBUI_PASSWORD`. Read a value only into a shell variable, never print it.
- **Init script**: `/etc/init.d/tiiny-bridge` is kept across sysupgrades; it was generated from the shipped script with the lab's values (LISTEN 0.0.0.0, device 172.27.3.45 over USB, Telegram polling, body cap 1 MiB, `GOMEMLIMIT=14MiB`, `GOGC=400`, `--pin-interval 30`). New settings appear only after replacing it with the shipped `go-bridge/tiiny-bridge.openwrt` (docs/UPGRADING.md).
- **Backups** of the original flash (u-boot, firmware, ART, config) and every flashed image: `~/tiiny-router-backups/2026-12-10/` on the owner's PC (mode 0700).
- **Flashing** (with the owner's go-ahead): stop the bridge, drop caches, `cat image | ssh root@192.168.1.1 'cat > /tmp/sysupgrade.bin'`, compare md5, `sysupgrade -T`, then `sysupgrade -v` (keeps settings), wait for `/health`.
- **Live check after every flash**: `/health`, `/stats` 401 without and 200 with the token, `/router/about` version, a short chat, MCP `tools/list`, and the CPU check: `top` %sys low, the bridge's `stime` and `workingset_refault_file` barely growing under 20 parallel requests (docs/field-notes.md section 1; never `GOGC` below 200 or `GOMEMLIMIT` below 14 MiB).

## 6. The Tiiny

- About 33 GB RAM shared by NPU models, web apps and the OpenWebUI Ollama (CPU-only, for `hf.co/` models). Native NPU models (Qwen3-Coder-30B-A3B-Turbo, Qwen3-Coder-Next, Qwen3-4B, ...) are fast; `hf.co/` models are slow (about 0.5 token/s for 7B-30B). For coding use the NPU Coder models.
- `hf.co/` models present at handoff: Llama-3.2-1B, Mistral-7B, Qwen3-30B-A3B (needs `num_ctx` 4096 to fit), GPTOSS-120B and deepseek-coder-33b (too big to run). The OpenWebUI account is set (WebUI → System → OpenWebUI account).
- Memory tools: `GET /router/hf/memory`, `hf-ps`, `hf-load`, `hf-unload`, MCP `tiiny_memory`/`tiiny_hf_*`, WebUI Memory / Free memory, `TIINY_HF_MAKE_ROOM`.

## 7. The owner's PC

- `~/.local/bin/tiiny-bridge` (rebuild with `scripts/install-pc.sh` or `go build` in `go-bridge/`).
- Token in `~/.config/tiiny-bridge/token` (0600); every `--cli` command and `mcp-sync` read it.
- Claude Code: user-scope MCP server `tiiny` (currently `http://tiiny-bridge.local:11435/mcp`), kept current by a SessionStart hook (`tiiny-bridge cli mcp-sync --install-hook`).
- Claude Code project memory for this repo lives in `~/.claude/projects/-home-ot4-Documents-tiinylocalbridge/memory/` (interpreter policy, no trailers, router live check, owner usage priorities).
- Session notes from 2026-12-10 (findings, plans, integration reports): `~/.config/Claude/side-session-notes/local_9009fbfa-d9e4-4838-a950-5d050011e58d/` (agent-rules.md is the rule sheet given to fix agents).

## 8. Open work

**Next (owner is waiting for these)**
1. Once the owner has power-cycled the router, check WAN `/health` and investigate the bridge stall without repeating the timed-out model-store request blindly.
2. With the owner's deployment approval, verify that an image fits, deploy the new Telegram changes, and test model listing, model selection, model startup and chat on the real device. Flash only when specifically requested, followed by the live check in section 5.
3. Continue the requested Telegram-WebUI parity in safe, tested slices; never expose tokens or transmit secrets through Telegram.

**Known gaps found but not fixed**
- **Security on the WAN side**: the router image has no firewall and root has no password. SSH is bound to the LAN, and the bridge needs its token, but any other service added later would be open to the home network. Decide: ship a minimal firewall in the image (RAM cost to measure live) or keep the bind-to-LAN approach; set a root password or SSH key either way.
- **Live checks not done yet**: the owner reached the WebUI and tested Telegram status, model listing and chat on 0.3.1, but the newer local changes and the full WebUI have not been verified on the router. Scheduled agent runs, external MCP servers and the PC runner also need live checks (docs/tasks/LIVE-CHECKS.md).
- **Repeated device discovery**: when the Tiiny's `/v1/models` probe fails the bridge runs a full discovery every monitor tick; the log noise is fixed, the root cause (why the probe fails) needs a live look.
- **MCP protocol version**: the bridge's own MCP server answers `initialize` with `2024-11-05`; current clients accept it, but newer ones may want `2025-06-18` (the external-MCP client already speaks it).
- **Wi-Fi**: the router image has no Wi-Fi drivers to save RAM; using the router as an access point again needs `KEEP_WIFI=1` and a live check of memory and CPU.
- **Tiiny housekeeping**: an AutoGPT database web app (`wa-autogpt-postgres`) runs on the Tiiny and uses RAM; stop it if it is not used (`TIINY_HF_MAKE_ROOM=all` stops it automatically when an hf.co model needs room).
- `go-bridge/main_test.go` is excluded from the MIPS test run because it also holds CLI tests; split the CLI tests out so its router tests run under qemu again.
- The `/router/hf/ollama/load` route and `tiiny_hf_load` do not pass Ollama `options` (e.g. `num_ctx`); Qwen3-30B-A3B only fits with a smaller context. Add an optional `options`/`num_ctx` and use it in make-room retries.
- Telegram chat may call the native OpenAI URL rather than the hf.co path for `hf.co/` models (unverified); the `X-Tiiny-Freed` information may be lost on `/anthropic` replies.
- Web-app start and stop send `app_container_name` everywhere (WebUI, Telegram, MCP, CLI, make-room), as the device's recorded OpenAPI schema asks (`go-bridge/tiiny-discovery.md`); a live start and stop from the WebUI, Telegram and MCP is still to be checked.
- The Tiiny's `/api/v1/sys/status` memory fields are read loosely; confirm the field names and tighten.
- Teredo (2001::/32) is not unwrapped by the SSRF check (NAT64, 6to4 and IPv4-compatible are).
- The external-MCP PC runner listens on a LAN port; an outbound (polling) runner without a listening port is phase 2.
- `cmd | tail` in AGENTS.md section 2 hides exit codes (the verify-gate skill uses the safe pattern); AGENTS.md is the owner's to change.

**STATUS.md rows still open** (docs/tasks/STATUS.md): W2 dashboard sparklines, W7 PWA, W8/N10 onboarding wizard, T2/E-TG-1 Telegram streaming edits, T4 Telegram formatting, WF3 router AP management, WF4 Wi-Fi client list, I18N-3 WebUI language shell, I18N-4 tgcloud translations (todo / in-progress); SV7 tgcloud deploy, D2 licence, K1 exploit material, J4 Vault isolation (needs-owner); P3b, H-WIDE-3, H-WIDE-4 (blocked: sharded GGUF and safetensors conversion need tools we do not ship).

**Owner decisions still open** (each has a safe default in place)
- `/stats` and `/metrics`: accept only GET/HEAD?
- Config import: may it change the offline mode?
- tgcloud with an agent model as `DEFAULT_MODEL` is refused; keep?
- Router LAN address if the home network also uses `192.168.1.x`.
- SSH from the home network: only after a root password is set.

## 9. How to do it (recipes)

All commands run on the owner's PC unless they start with `ssh`. `R` is the bridge address; the token is read into a variable and never printed.

```bash
R=http://192.168.1.1:11435            # or http://tiiny-bridge.local:11435, or the WAN address
T="$(cat ~/.config/tiiny-bridge/token)"
```

### Check that everything works
```bash
tiiny-bridge --cli --url "$R" health
curl -s -o /dev/null -w '%{http_code}\n' "$R/stats"                       # 401 without token
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $T" "$R/stats"   # 200
tiiny-bridge --cli --url "$R" about                                       # version
```
### Open the bridge WebUI

- From the home network, open **http://192.168.8.191:11435/**. This is the router's WAN address observed on 2026-12-11; it is assigned by the home router and may change. If it does, find `tiiny-bridge` in the home router's connected devices and use its current IP with port `11435`. A DHCP reservation can keep the address stable.
- From a PC directly connected to a router LAN port, open **http://192.168.1.1:11435/**. The router has no DHCP server, so the PC needs a static address in `192.168.1.0/24`, distinct from `192.168.1.1`.
- **http://tiiny-bridge.local:11435/** is an alternative only where the name resolves. A bridge running on the PC itself uses **http://127.0.0.1:11435/**.

In the page header, select **Settings**, enter the bridge admin token in **Bridge token**, and select **Save Token**. On the owner's PC the token is in `~/.config/tiiny-bridge/token`; open that file locally and copy its contents without sharing them in chat or logs. This is the bridge token, not the Telegram bot token. The browser stores it locally; use a trusted browser and device.

The URLs above use HTTP: the token and traffic are not encrypted on the network. Use them only on a trusted network, not over the public internet. If the page does not load, check the router's current address and port; if protected panels return 401, check the saved bridge token.

### Use a model
- Any OpenAI client: base URL `$R/v1`, API key = the token (Codex reads `TIINY_API_KEY`, see docs/pc-setup.md).
- Anthropic clients: `$R/anthropic`, `ANTHROPIC_AUTH_TOKEN` = the token (Claude Code with non-Claude models is unsupported by Anthropic).
- Quick test: `curl -s -H "Authorization: Bearer $T" -H 'Content-Type: application/json' -d '{"model":"Qwen/Qwen3-Coder-30B-A3B-Instruct-Turbo","messages":[{"role":"user","content":"hi"}],"max_tokens":20}' "$R/v1/chat/completions"`
- List models: `tiiny-bridge --cli --url "$R" models`

### HuggingFace models
```bash
tiiny-bridge --cli --url "$R" hf-pull hf.co/<owner>/<repo>:<quant>    # the Tiiny downloads it
tiiny-bridge --cli --url "$R" hf-models                                # what is pulled
tiiny-bridge --cli --url "$R" hf-mem                                   # Tiiny RAM and what could be freed
tiiny-bridge --cli --url "$R" hf-ps                                    # what is loaded
tiiny-bridge --cli --url "$R" hf-load hf.co/<owner>/<repo>:<quant> 30m
tiiny-bridge --cli --url "$R" hf-unload --all                          # free all Ollama RAM
tiiny-bridge --cli --url "$R" hf-del hf.co/<owner>/<repo>:<quant>      # delete for good
```
A model that needs more RAM than is free: unload others first, stop an NPU model, or send `"options":{"num_ctx":4096}` on `$R/ollama/api/chat`. OpenWebUI account: WebUI → System → OpenWebUI account.

### MCP (Claude Code and others)
```bash
tiiny-bridge cli mcp-sync                 # find the bridge, point the user-scope `tiiny` MCP entry at it
tiiny-bridge cli mcp-sync --print         # config for other clients (token masked)
tiiny-bridge cli mcp-sync --install-hook  # refresh at every Claude Code session start
```
When the bridge moves to an address mcp-sync cannot guess (e.g. the router's WAN address), add it to `~/.config/tiiny-bridge/mcp-sync.json`: `"extra_candidates": ["http://<address>:11435"]`, then run `tiiny-bridge cli mcp-sync`. In a running Claude Code session use `/mcp` to reconnect.

### Telegram bot
WebUI → Connect → Telegram: bot token from @BotFather, your numeric Telegram user ID in the allowed users and the admin users, mode polling, Save. The router needs internet. Then send `/start`, `/status`, `/model`, and a chat message to the bot.

### Change code
1. Read the matching skill in `.claude/skills/` (add-setting, add-route, add-telegram-command, add-mcp-tool, webui-change, go-bridge-tests).
2. Write the test first, then the code.
3. `sh .claude/skills/verify-gate/gate.sh /tmp/<somewhere>/verify.log` until `PASS (VERIFY OK, exit 0)`; with `VERIFY_RACE=1` before a release.
4. Commit with `.claude/skills/commit-change` (stage by name, check-staged.sh, no trailers). Add a CHANGELOG `[Unreleased]` line and, for behaviour changes, a docs/UPGRADING.md line.

### Build and flash the router (only with the owner's go-ahead)
```bash
SKIP_REGEX= sh .claude/skills/mips-router-budget/qemu-test.sh          # MIPS tests
# image: go-bridge/build-openwrt-wr1043nd-v1.sh with KEEP_WIFI=0 (see section 4), then:
I=<path>/openwrt-22.03.5-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin
ssh root@192.168.1.1 '/etc/init.d/tiiny-bridge stop; sync; echo 3 > /proc/sys/vm/drop_caches'
ssh root@192.168.1.1 'cat > /tmp/sysupgrade.bin' < "$I"
md5sum "$I"; ssh root@192.168.1.1 'md5sum /tmp/sysupgrade.bin; sysupgrade -T /tmp/sysupgrade.bin && (sysupgrade -v /tmp/sysupgrade.bin >/dev/null 2>&1 </dev/null &)'
until curl -s -o /dev/null -w '%{http_code}' "$R/health" | grep -q 200; do sleep 5; done
```
Then the live check from section 5. From the WAN side there is no SSH: plug the PC into a router LAN port (static address in 192.168.1.0/24, the router has no DHCP server), or use the WebUI firmware upload.

### Release (only when the owner asks)
Bump `bridgeVersion` in `go-bridge/project_info.go`, cut `## [X.Y.Z] - date` in CHANGELOG.md and the compare links, gate with race, qemu, build image and the six binaries (section 4), `sha256sum * > SHA256SUMS`, flash and check, then:
```bash
git push origin main
git tag -a vX.Y.Z -m "tiiny-bridge X.Y.Z" && git push origin vX.Y.Z
gh release create vX.Y.Z --title "vX.Y.Z — ..." --notes-file NOTES.md <binaries> <image> SHA256SUMS
```

### Router network changes
- LAN address clash with the home network: `ssh root@192.168.1.1 "uci set network.lan.ipaddr='192.168.2.1'; uci commit network; /etc/init.d/network reload"` (the session drops; give the PC an address in the new network, update `R` and mcp-sync).
- Read the router's WAN address: `ssh root@192.168.1.1 'ip -4 addr show eth0.2'`.
- Recover a broken router: `scripts/router-restore.sh` (dry run by default) and go-bridge/router-restore.md; the original flash is in `~/tiiny-router-backups/2026-12-10/`.

## 10. Prompt for the next session

Copy this into a new Claude Code (or other agent) session opened in the repository:

```text
You continue the tiiny-bridge project in this repository (Go 1.22 stdlib gateway in go-bridge/ in front of a Tiiny AI Pocket Lab; runs on a TP-Link TL-WR1043ND v1 OpenWrt router, also Pi/x86-64/PC). Reply to me in Hungarian; write code, docs and commits in English.

Read first, in this order, and follow them: docs/HANDOFF.md (state, rules, open work), AGENTS.md (binding rules and repository map), docs/field-notes.md (what live use taught), CHANGELOG.md [0.3.1] and [0.3.0], and the skills in .claude/skills/ (verify-gate, commit-change, go-bridge-tests, mips-router-budget, webui-change, add-setting, add-route, add-telegram-command, add-mcp-tool, integrate-branches, tiiny-token-saver).

Hard rules: follow AGENTS.md invariant 11 everywhere, including helper scripts; no secrets in code, tests, docs, logs, commits or chat (read the router token only into shell variables, never print it); commits with Conventional Commit messages, identity 4r04x4t, no Co-authored-by or other trailer lines, only after the gate printed VERIFY OK (sh .claude/skills/verify-gate/gate.sh <log>); do not edit AGENTS.md, EXTENSION-PROPOSAL*.md, IMPLEMENTATION-PROMPT.md or CLAUDE.md; do not commit the untracked HANDOFF-PROMPT*.md files; push, tag and release only when I ask; flash the router only when I ask, and after every flash do the live check in docs/HANDOFF.md section 5 (CPU %sys, stime, refaults; never GOGC < 200 or GOMEMLIMIT < 14MiB on the router). Act yourself when you have the access instead of giving me long step lists; keep replies short; tell me plainly what failed.

Access: the router's SSH is LAN-only; I want work done from the home network over WAN, where the last observed bridge address was http://192.168.8.191:11435. Do not expose SSH on WAN. The bridge token is in ~/.config/tiiny-bridge/token (0600); the CLI is ~/.local/bin/tiiny-bridge (`tiiny-bridge --cli --url <bridge> ...`); Claude Code has the `tiiny` MCP server (user scope) kept current by mcp-sync.

Start with docs/HANDOFF.md section 8 "Next": restore and investigate WAN bridge access after my power-cycle, then continue the Telegram-WebUI parity work. The recent Telegram changes are local and not deployed; get my approval before deployment and flash only when I specifically ask. Then work through "Known gaps", one concern per commit, gate green each time.
```
