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
read -r -p "OpenWebUI e-mail: " E; read -r -s -p "OpenWebUI password: " P; echo; printf 'OPENWEBUI_EMAIL="%s"\nOPENWEBUI_PASSWORD="%s"\n' "$E" "$(printf '%s' "$P" | sed 's/[\\"$`]/\\&/g')" | ssh root@192.168.1.1 'cat >> /etc/tiiny-bridge/secrets.env && chmod 600 /etc/tiiny-bridge/secrets.env && /etc/init.d/tiiny-bridge restart'; unset E P
```

For a bridge on a PC, set `OPENWEBUI_EMAIL` and `OPENWEBUI_PASSWORD` in its environment instead (or `--openwebui-email` / `--openwebui-password`).

`OPENWEBUI_BOOTSTRAP_EMAIL` / `OPENWEBUI_BOOTSTRAP_PASSWORD` are an alternative: with them the bridge signs in once, replaces the password with a random one and keeps it in `/etc/tiiny-bridge/state/openwebui.cred`. The bootstrap password stops working after that.

### Check it

```bash
TOKEN="$(ssh root@192.168.1.1 '. /etc/tiiny-bridge/secrets.env && printf "%s\n" "$BRIDGE_AUTH_TOKEN"')"
curl -s -H "Authorization: Bearer $TOKEN" http://192.168.1.1:11435/v1/models | grep -o '"hf.co/[^"]*"'
```

The pulled `hf.co/` models are listed next to the native ones. If they are missing, the reply carries an `X-Tiiny-OpenWebUI-Error` header that says why. `GET /health` shows `openwebui_auth_ok`.

## 2. Pull a model

The Tiiny downloads the file over its own internet connection; the router does not need internet for a pull by exact name.

```bash
BRIDGE_AUTH_TOKEN="$TOKEN" tiiny-bridge --cli --url http://192.168.1.1:11435 hf-pull hf.co/<owner>/<repo>:<quant>
```

- A pasted `https://huggingface.co/<owner>/<repo>/...` link works too; the bridge turns it into `hf.co/<owner>/<repo>[:quant]`.
- When the router has internet, the bridge first checks the file size on HuggingFace and refuses a model that does not fit (`model_too_large`) or a sharded GGUF. Without router internet the check is skipped and the reply says `"preflight":"skipped_router_offline"` (`hf-pull` prints this as a sentence on stderr). `--skip-preflight` always skips it.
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

The first request loads the model into the Tiiny's RAM, which takes from seconds (1B) to minutes (tens of GB); see section 4 to load it first. A model of 100 GB (for example a DeepSeek V4 Flash GGUF) does not fit the Tiiny's 32 GiB and will not run.

## 4. Memory: load, check, unload

hf.co/ models run in the Tiiny's Ollama on the **CPU**, in host RAM. The Tiiny has about 33 GB (Ollama counts 32.1 GiB), shared with everything else on it: the NPU models also hold host RAM, and so does every running web app. Ollama keeps a model loaded for a while after each request (`keep_alive`); a second large model then may not fit.

| What | Route | MCP tool | CLI (PC) | WebUI (GGUF fallback card) |
|---|---|---|---|---|
| Overview: Tiiny RAM, loaded Ollama models, running NPU models and web apps, what the bridge could free | `GET /router/hf/memory` | `tiiny_memory` | `hf-mem` | Memory |
| Loaded hf.co models (size, `expires_at`) | `GET /router/hf/ollama/ps` | `tiiny_hf_ps` | `hf-ps` | Memory |
| Load a model and keep it (`keep_alive`, default `30m`; `-1` = until unloaded) | `POST /router/hf/ollama/load {"model","keep_alive"}` | `tiiny_hf_load` | `hf-load <model> [keep_alive]` | Load |
| Unload one model | `POST /router/hf/ollama/unload {"model"}` | `tiiny_hf_unload` | `hf-unload <model>` | Unload |
| Unload every hf.co model | `POST /router/hf/ollama/unload {"all":true}` | `tiiny_hf_unload` with `all` | `hf-unload --all` | Free memory |
| Stop an NPU model (frees its host RAM too) | `POST /api/v1/models/<id>/stop` | `tiiny_model_control` `stop` | `unload <id>` | Models |

All of these need the admin token. Load and unload are in the audit trail.

**Before a chat with a large model**, load it first (`tiiny_hf_load`) and check it with `tiiny_hf_ps`: loading 5 GB from disk on the CPU takes a minute or more, 20 GB several minutes, and meanwhile the Tiiny's CPUs are at 100 %.

**Timeout.** hf.co/ requests wait up to `--hf-timeout` / `TIINY_HF_TIMEOUT` seconds (default 900) for the first reply bytes, instead of the general `--timeout` (240). MCP `tiiny_chat` streams from Ollama internally, so only the load counts against it. When it runs out the answer is `504 model_loading_timeout`: load the model first, check `ps`, or raise the setting.

**Making room automatically.** When Ollama refuses a model with "requires more system memory (X) than is available (Y)", the bridge frees memory and retries the request once, on every route (`/v1`, `/anthropic`, `/ollama`, agents, MCP, `/router/hf/ollama/load`). `--hf-make-room` / `TIINY_HF_MAKE_ROOM` (WebUI: Settings) decides how far it goes:

| Mode | What the bridge frees | Typically frees |
|---|---|---|
| `off` | nothing; the answer is `507 model_too_large_for_memory` | — |
| `ollama` (default) | other loaded hf.co models, the one that would expire first first, until enough is free; never the requested model | the model's size as `ps` shows it, e.g. about 4–5 GB for a 7B/8B Q4_K_M, 9 GB for 14B Q4, 19–20 GB for 32B Q4 |
| `all` | as `ollama`, then every running NPU model (the one in `TIINY_PINNED_MODEL` too: its pin watchdog starts it again later, which may take the memory back) and every web app except `wa-openwebui` and its Ollama | an NPU model's host RAM (several GB for a large model; compare `tiiny_memory` before and after), a web app a few hundred MB to a few GB |

What was freed comes back in the `X-Tiiny-Freed` header, a `tiiny_freed` field on JSON answers (a `freed` field on `/router/hf/ollama/load`), a line in the `tiiny_chat` result, and the log and audit trail (`hf_make_room`). A model larger than the Tiiny's whole RAM is refused at once, without unloading anything.

**What fits.** With nothing else loaded, a GGUF of up to about 30 GB loads; with NPU models running, plan for much less (`tiiny_memory` shows the free RAM). Rough sizes in RAM: 1–3B Q4 1–2 GB, 7–8B Q4_K_M 4–5 GB, 14B Q4 9 GB, 32B Q4 19–20 GB, 70B Q4 about 40 GB (does not fit).

## 5. Errors

| Answer | Meaning | What to do |
|---|---|---|
| `503 openwebui_unavailable` "credentials not configured" | No OpenWebUI account on the bridge | Step 1 |
| `502 openwebui_auth_failed` | The stored account was refused | Check e-mail and password (step 1), restart the bridge |
| `503 openwebui_unavailable` | OpenWebUI is not running or not reachable | The bridge tries to start `wa-openwebui`; retry, or check `GET /router/hf/ollama/status` |
| `404 model_not_found` (with a pull hint) | The model is not pulled | Step 2 |
| `400 model_no_tools` | The GGUF has no tool template, and the client sent tools (Claude Code always does) | Use it without tools (MCP `tiiny_chat`, plain chat) or pick another model |
| `504 model_loading_timeout` | The model did not answer within `--hf-timeout`; Ollama is most likely still loading it | Load it first (`tiiny_hf_load`), check `tiiny_hf_ps`, or raise `TIINY_HF_TIMEOUT` (section 4) |
| `507 model_too_large_for_memory` (with the numbers) | The model does not fit in the free RAM, and making room did not help or is `off` | `tiiny_memory`, unload other models, stop NPU models, set `TIINY_HF_MAKE_ROOM=all`, or pull a smaller quantization (section 4) |
| `503 router_offline` | HuggingFace search without router internet | Pull by exact name, or give the router internet (WAN cable, or LAN gateway and DNS) |
