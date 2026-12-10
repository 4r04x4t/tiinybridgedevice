# HuggingFace models through the Tiiny's OpenWebUI

The Tiiny runs two model back ends:

- **Native NPU models** (`Qwen/Qwen3-4B-Instruct-2507`, `Qwen/Qwen3-Coder-Next`, ...): installed from the Tiiny model store. They need nothing extra.
- **HuggingFace GGUF models** (`hf.co/<owner>/<repo>:<quant>`): pulled into the Ollama that runs inside the Tiiny's OpenWebUI web app (`wa-openwebui`, port 9891). They run on the Tiiny's CPU and its 32 GiB of system RAM, not on the NPU, so large ones are slow.

OpenWebUI is a private back end: only the bridge talks to it, and `/webapp/9891/...` through the bridge answers `403 openwebui_private`. The bridge signs in to OpenWebUI with an account you give it once, and then uses `hf.co/` models on every route.

## 1. Give the bridge an OpenWebUI account (once)

### Find the account

The Tiiny's OpenWebUI starts with sign-in turned off in its user interface (`"auth": false` in `/api/config`), but its API still needs a signed-in user. Open it in a browser on the Tiiny's own network address (not through the router):

```
http://<Tiiny Wi-Fi IP>:9891
```

The page logs you in by itself. Open the profile (top right) → **Settings** → **Account**: the e-mail address is shown there. Set a new password there and keep it.

### Store it on the bridge

**In the WebUI (easiest):** open the bridge WebUI → **System** → **OpenWebUI account (for hf.co models)**, type the e-mail and the password and press **Save**. The bridge stores both in `/etc/tiiny-bridge/secrets.env`, uses them at once (no restart) and signs in right away: the status line says "Signed in as ..." or why the sign-in failed. The account stays saved even when the sign-in fails, so you can fix OpenWebUI and press **Test sign-in** later. The password is never shown again; the field only says whether one is saved. The same works from a script with `POST /router/openwebui-account` (`{"email","password"}`, `{"test":true}` or `{"clear":true}`; admin token, LAN only).

An account set here wins over a credential the bridge rotated from the bootstrap login (below); clearing it falls back to that one.

**Over ssh (alternative):** on a router the account goes into `/etc/tiiny-bridge/secrets.env` (mode 0600). Run this in a **real terminal** on your PC (it asks for both values, the password is not shown, and nothing ends up in the shell history):

```bash
read -p "OpenWebUI e-mail: " E; read -s -p "OpenWebUI password: " P; echo; printf 'OPENWEBUI_EMAIL="%s"\nOPENWEBUI_PASSWORD="%s"\n' "$E" "$P" | ssh root@192.168.1.1 'cat >> /etc/tiiny-bridge/secrets.env && chmod 600 /etc/tiiny-bridge/secrets.env && /etc/init.d/tiiny-bridge restart'; unset E P
```

For a bridge on a PC, set `OPENWEBUI_EMAIL` and `OPENWEBUI_PASSWORD` in its environment instead (or `--openwebui-email` / `--openwebui-password`).

`OPENWEBUI_BOOTSTRAP_EMAIL` / `OPENWEBUI_BOOTSTRAP_PASSWORD` are an alternative: with them the bridge signs in once, replaces the password with a random one and keeps it in `/etc/tiiny-bridge/state/openwebui.cred`. The bootstrap password stops working after that.

### Check it

```bash
TOKEN="$(ssh root@192.168.1.1 'sed -n "s/^BRIDGE_AUTH_TOKEN=\"\(.*\)\"$/\1/p" /etc/tiiny-bridge/secrets.env')"
curl -s -H "Authorization: Bearer $TOKEN" http://192.168.1.1:11435/v1/models | grep -o '"hf.co/[^"]*"'
```

The pulled `hf.co/` models are listed next to the native ones. If they are missing, the reply carries an `X-Tiiny-OpenWebUI-Error` header that says why. `GET /health` shows `openwebui_auth_ok`.

## 2. Pull a model

The Tiiny downloads the file over its own internet connection; the router does not need internet for a pull by exact name.

```bash
BRIDGE_AUTH_TOKEN="$TOKEN" tiiny-bridge --cli --url http://192.168.1.1:11435 hf-pull hf.co/<owner>/<repo>:<quant>
```

- A pasted `https://huggingface.co/<owner>/<repo>/...` link works too; the bridge turns it into `hf.co/<owner>/<repo>[:quant]`.
- When the router has internet, the bridge first checks the file size on HuggingFace and refuses a model that does not fit (`model_too_large`) or a sharded GGUF. Without router internet the check is skipped and the reply says `"preflight":"skipped_router_offline"`. `--skip-preflight` always skips it.
- HuggingFace **search** (`/router/hf/search`) runs on the bridge and needs router internet; without it the answer is `503 router_offline`.

## 3. Use it

Use the full name, for example `hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M`, as the model on any route:

| Client | How |
|---|---|
| OpenAI-compatible (Codex, scripts) | `POST /v1/chat/completions`, `/v1/completions`, `/v1/responses` with `"model": "hf.co/..."` |
| Anthropic-compatible | `POST /anthropic/v1/messages` with `"model": "hf.co/..."` |
| Ollama clients | `/ollama/api/chat`, `/ollama/api/generate` |
| MCP (Claude Code, Cursor, ...) | tool `tiiny_chat` with `model` set to the `hf.co/...` name; `tiiny_list_models` lists them |
| Telegram | `/model hf.co/...` |

MCP example from Claude Code (after `claude mcp add`, see go-bridge/mcp-setup.md): ask "use the tiiny MCP tiiny_chat with model hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M and say hello".

The first request loads the model into the Tiiny's RAM, which takes from seconds (1B) to minutes (tens of GB). A model of 100 GB (for example a DeepSeek V4 Flash GGUF) does not fit the Tiiny's 32 GiB and will not run.

## 4. Errors

| Answer | Meaning | What to do |
|---|---|---|
| `503 openwebui_unavailable` "credentials not configured" | No OpenWebUI account on the bridge | Step 1 |
| `502 openwebui_auth_failed` | The stored account was refused | Check e-mail and password (step 1), restart the bridge |
| `503 openwebui_unavailable` | OpenWebUI is not running or not reachable | The bridge tries to start `wa-openwebui`; retry, or check `GET /router/hf/ollama/status` |
| `404 model_not_found` (with a pull hint) | The model is not pulled | Step 2 |
| `400 model_no_tools` | The GGUF has no tool template, and the client sent tools (Claude Code always does) | Use it without tools (MCP `tiiny_chat`, plain chat) or pick another model |
| `503 router_offline` | HuggingFace search without router internet | Pull by exact name, or give the router internet (WAN cable, or LAN gateway and DNS) |
