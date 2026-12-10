# Using the Tiiny with and without tiiny-bridge

The Tiiny works on its own. tiiny-bridge is an optional gateway in front of it. This page says what each setup gives you, so you can decide where the bridge is worth it.

> **Röviden (magyarul):** bridge nélkül a Tiiny a saját alkalmazásával és a saját API-jával működik a gépen, amihez USB-n vagy Wi-Fi-n kapcsolódik. A bridge ezt kiterjeszti: egy címen, tokennel, OpenAI/Anthropic-kompatibilis kliensekkel, MCP-vel, Telegrammal, WebUI-val és hf.co modellekkel éri el a Tiinyt a hálózat bármely gépe, plusz útvonal-, kvóta-, audit- és memóriakezelés. Ára: egy plusz réteg, amit telepíteni, frissíteni és egy kis routeren gondosan hangolni kell.

## Without the bridge

The Tiiny offers, on the computer it is connected to (USB network `172.x/30`, or its Wi-Fi address on your LAN):

- **TiinyOS desktop app**: model store, installing and starting NPU models, chat, device settings.
- **Its own HTTP APIs** on port 80, chosen by `Host:` header: OpenAI-compatible (`openai.api.tiiny`), Anthropic-compatible (`anthropic.api.tiiny`), Ollama-compatible (`ollama.api.tiiny`), plus auth, Wi-Fi, Vault and connector APIs (go-bridge/tiiny-interfaces.md lists them). A client must send the right `Host:` header and the device's own login token.
- **OpenWebUI** (web app on port 9891, over the Tiiny's Wi-Fi address) with an Ollama inside it, for HuggingFace GGUF models; you sign in and pull or chat there.
- **Discovery** on UDP 39217 and `/device.json` on TCP 39218.

Good for: one computer, plugged in or on the same Wi-Fi, using the TiinyOS app or tools that can set a `Host:` header and the device token.

Limits:

- Only reachable where the Tiiny is: the USB host, or its Wi-Fi network.
- The device token is the only key; there is no per-client token, quota or read-only access.
- Most third-party clients (Codex, Claude Code, Cursor, Aider, ...) cannot send the `Host:` header the Tiiny expects, so they cannot talk to it directly.
- No MCP server, no Telegram bot, no remote WebUI, no audit log, no usage statistics across clients.
- HuggingFace models only through OpenWebUI's own interface.

## With the bridge

tiiny-bridge runs on a router (TL-WR1043ND v1 image), a Raspberry Pi, an x86-64 box or the PC itself (docs/other-hardware.md, docs/pc-setup.md), holds the Tiiny's login, and serves one address, e.g. `http://<bridge>:11435`.

| Area | What the bridge adds |
|---|---|
| Reach | Every machine on the LAN (and over WireGuard or Tailscale) uses one address; the bridge reaches the Tiiny over USB and fails over to its Wi-Fi |
| Clients | Plain OpenAI and Anthropic routes (`/v1`, `/anthropic`) that Codex, Claude Code, Cursor, Aider, scripts and others use without a `Host:` trick; ready-made client configs (`/router/client-config`) |
| Access control | Bridge token (admin), client tokens with their own names, kiosk read-only token, per-client quotas, LAN-only admin routes, auth lockout |
| Models | Model aliases, autoload of a requested model, a pinned-model watchdog, installed models listed even when none runs |
| HuggingFace | `hf.co/...` models on every route (OpenAI, Anthropic, Ollama, MCP, Telegram, agents), pulls by exact name, memory overview, load/unload, automatic RAM freeing (docs/hf-models-openwebui.md) |
| MCP | An MCP server at `/mcp` (chat, models, Vault, agents, `local_*` file tools), external MCP servers and a PC runner behind it, `mcp-sync` to keep clients pointed at the bridge |
| Routing | Per-client route modes: local (Tiiny only), cloud, or auto with fallback; daily cloud budget |
| Agents | Built-in and custom agents, scheduled and event-triggered runs with approvals |
| Telegram | A bot for chat, models, status and admin commands, with admin/user roles |
| WebUI | A browser UI for status, models, chat, media, Vault, network and settings |
| Operations | Health checks with self-repair, audit log, usage history, logs, router administration, firmware upgrade from the WebUI |
| Guardrails | Output-token cap, context trimming, body and JSON-size limits, structured-output repair |

## What the bridge costs

- **Another component to run and update.** On the TL-WR1043ND v1 it is a firmware image; elsewhere a binary and a service.
- **Latency.** One extra hop. On a PC or Pi it is negligible; on the 400 MHz router a short chat still answers in about 0.5 s, but a cold first call or a large model list takes seconds.
- **A tiny router needs care.** 24.9 MB of RAM is tight: the image leaves out the Wi-Fi drivers and the bridge runs with tuned GC settings. Releases are checked live for CPU load (docs/field-notes.md, docs/tasks/BUDGET.md). A Raspberry Pi or x86-64 host has none of these limits.
- **Secrets on the bridge.** It holds the Tiiny login, the OpenWebUI account, cloud keys and bot tokens in `/etc/tiiny-bridge/secrets.env` (mode 0600). Protect the bridge host like the Tiiny itself.
- **Not a replacement for the TiinyOS app.** Device activation, firmware updates of the Tiiny and the model store's first install of a model still happen in the TiinyOS app.

## Which setup when

| Situation | Recommendation |
|---|---|
| One PC, Tiiny on its USB, TiinyOS app is enough | Without the bridge |
| One PC, but you want Codex / Claude Code / Cursor to use the Tiiny | Bridge on the PC (`scripts/install-pc.sh --local-bridge`) |
| Several machines on the LAN, phone, Telegram, or remote access | Bridge on a router, Pi or small server |
| HuggingFace models from any client, or MCP | With the bridge |
| Lowest latency and least to maintain | Without the bridge, or the bridge on the PC |
