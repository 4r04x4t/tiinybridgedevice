# Field notes (live use on the router and the Tiiny)

What was learned by running tiiny-bridge on the real TP-Link TL-WR1043ND v1 against a real Tiiny, 2026-12-10 (releases 0.3.0 and 0.3.1). Each item says what happened, why, and what changed. Measured numbers are in docs/tasks/BUDGET.md.

## 1. Router speed

**What happened.** After the day's feature work the bridge became unusable on the router: `GET /health` took 55 s, `/v1/models` up to 3 minutes, a chat did not finish in 5 minutes, and MCP clients gave up. The single 400 MHz core showed 90-100% `sys` even when idle.

**Why.** The router has 24.9 MB of RAM, about 7 MB of it kernel slab. The stripped bridge had grown from 7.8 MB to 10.35 MB. Its code pages no longer fit the page cache, so the kernel kept dropping them and decompressing them again from the xz squashfs. Every Go GC cycle touched code all over the binary and made it worse (`GOGC=50`); a lower memory limit (`GOMEMLIMIT=8MiB`, tried that day) made it far worse. The 386 and qemu-mips tests could not show this: they run with fake devices, no real traffic and no real flash.

**What fixed it**, all together:

- `GOGC=400` and `GOMEMLIMIT=14MiB` in the init script (never lower GOGC below 200 or the limit below 14 MiB on this router).
- A smaller router binary: PC-only code (CLI, local-mode hook, PC tools, PC runner) is left out of the MIPS build by build tags, and the main package is built with `-gcflags=-l`: 10.35 MB → 9.77 MB.
- No program starts on the request path: `/router/info` reads `/proc` and system calls instead of forking five tools.
- The WebUI refresh sends its requests two at a time and sets the router clock only when it is wrong.
- The image leaves out the Wi-Fi drivers (`KEEP_WIFI=0`, about 1.3 MB of kernel memory; the radio was off anyway). Free memory went from 6.0 MB to 11.6 MB, and the flash keeps 1.6 MB for settings instead of 640 KB.
- The device probe runs every 30 s instead of 20 s.

**Result.** Idle kernel time per minute went from about 46 s to 0.3 s; `/health` 0.2 s, an MCP `tools/list` 0.04 s, a short chat with Qwen3-4B 0.55 s.

**Lesson.** Every router release needs a live check of `%sys`, the bridge's `stime` and `workingset_refault_file` under a small load (docs/tasks/LIVE-CHECKS.md). Binary size is a performance budget on this router, not only a flash budget.

**Follow-up, 2026-12-23.** The router was fast after a restart and stalled again after about 20 minutes, even with nobody using it. With `GOGC=400` Go did not collect once, the bridge grew from 2 MB to 9 MB, and its own code was evicted again. The bridge now releases garbage by itself (docs/tasks/BUDGET.md, "Slow growth until the router stalls"). The live check after a restart was too short to see it: watch an idle router for at least 40 minutes.

## 2. Bugs only the real device showed

- **Alias autoload unloaded every model.** A request for the alias `default` tried to start a model literally named `default`, got 404 and then ran `unload_all` on the Tiiny. Aliases are now resolved, an unknown model answers `404 model_not_found` at once, and an unknown name never unloads anything.
- **Memory check on the wrong number.** The health probe read `MemFree` and reported a healthy router as low on memory; it now reads `MemAvailable`.
- **Key prefix in the start log.** The log line showed the first characters of the device API key; it now says only `tiiny_key=set`.
- **Clock drift.** Without a battery clock or working NTP, the router restarted 49 minutes behind; the bridge now sets the clock from the Tiiny when it is more than two minutes off.
- **Empty model list.** The Tiiny's own `/v1/models` lists only running models; with nothing running, clients saw `"data": null`. The bridge now lists the installed chat models (a request starts one) and answers an empty array instead of `null`.
- **MIPS-only test failures** (no `/etc/hosts` in the qemu container, a duplicate scheduled-run message on the slower CPU) were caught by the qemu run, not by the amd64 gate.

## 3. The router has no internet; the Tiiny does

The router's WAN port has no cable; only the Tiiny has internet (its own Wi-Fi).

- **Pulls work:** the Tiiny downloads `hf.co/<owner>/<repo>:<quant>` models itself. The bridge's size check needs the router's internet, so without it the check is skipped and the reply says `"preflight":"skipped_router_offline"`.
- **HuggingFace search does not work** without router internet; it answers `503 router_offline` with the reason and the fix (WAN cable, or LAN gateway and DNS).
- Pasted `https://huggingface.co/...` links are turned into `hf.co/...` names.

## 4. HuggingFace models (`hf.co/...`)

- They run in the Ollama inside the Tiiny's OpenWebUI, on the **CPU and the system RAM** (about 33 GB in total, shared with the NPU models and web apps), not on the NPU.
- The bridge needs an OpenWebUI account to use them. OpenWebUI reports sign-in as off in its UI, but its API still needs a user. The account is set once: WebUI → System → OpenWebUI account (docs/hf-models-openwebui.md).
- **Size:** a 61 GiB, 100 GiB or 20 GiB model does not start; the bridge now says so (`507 model_too_large_for_memory` with the numbers) and can free RAM by itself (`TIINY_HF_MAKE_ROOM`: other Ollama models, and with `all` also NPU models and idle web apps). `GET /router/hf/memory` (WebUI Memory, CLI `hf-mem`, MCP `tiiny_memory`) shows what uses the RAM.
- **Speed:** a 7B model took about 10 minutes for 300 tokens including loading. The bridge's timeout for `hf.co` models is now 900 s (`TIINY_HF_TIMEOUT`) and MCP `tiiny_chat` streams them.

### Comparison: same task, two models

Task: a Go `Fib` function and a table-driven test in two files.

| | `hf.co/bartowski/Mistral-7B-Instruct-v0.3-GGUF:Q4_K_M` (CPU) | `hf.co/Qwen/Qwen3-30B-A3B-GGUF:Q4_K_M` (CPU, `num_ctx` 4096) | `Qwen/Qwen3-Coder-30B-A3B-Instruct-Turbo` (NPU) |
|---|---|---|---|
| Time | 612 s, cold start included | 666 s for 309 tokens (about 0.5 token/s), already loaded | 48 s, cold start included |
| Result | off-by-one bug; its own test fails | correct; its test passes | correct; all 11 test cases pass |

The 30B MoE model needs 26.3 GiB with its default context and did not fit even after the bridge freed the other Ollama models (25.1 GiB free); with `"options":{"num_ctx":4096}` on `/ollama/api/chat` it loaded in 26 s.

**Lesson.** Use the Tiiny's NPU models for everyday work and coding; use `hf.co` models when a specific model exists only on HuggingFace and slowness is acceptable.

## 5. Clients and MCP

- The main way to use the Tiiny is the bridge's OpenAI and Anthropic routes (Codex, Claude Code, scripts). MCP is a supplement, for letting an agent hand work to the Tiiny or manage models.
- `tiiny-bridge cli mcp-sync` finds the bridge where it is plugged in now and keeps Claude Code's user-scope `tiiny` MCP entry current; `--install-hook` runs it at every Claude Code session start. The token lives in `~/.config/tiiny-bridge/token` (mode 0600), so no session has to ask for it.
- Token variables differ by client: the CLI reads `BRIDGE_AUTH_TOKEN` or the token file, Codex reads `TIINY_API_KEY` (docs/pc-setup.md has the table).
- An MCP client with a short timeout fails on the router's first, cold request; with the speed fixes above this is no longer an issue for NPU models.

## 6. Process

- The amd64 gate, the 32-bit (386) stage, the race detector and the qemu-mips run all passed while the router was unusable. Only the live check caught it. Keep the live CPU check in the release routine.
- Flash with settings kept (`sysupgrade` of the release image); the init script in `/etc/init.d/tiiny-bridge` is kept across upgrades, so new settings appear only after it is replaced with the shipped one (docs/UPGRADING.md says when).
- Before flashing, stop the bridge and drop caches: the 6.5 MB image has to fit into the router's RAM-backed `/tmp`.
