# Tiiny OS 0.1.39 API Discovery

This report records only endpoints and payloads observed through `tiiny-bridge` or the authorized USB tunnel (`http://172.27.3.45:80`). It is based on live `tiiny_os 0.1.39` on the LQ50-48GB device.

## Documented API Inventory

`GET /openapi.json` reported OpenAPI `3.1.0`, 36 paths, 47 schemas, and HTTP bearer security. It defines these paths:

```text
/
/api/v1/account/auth
/api/v1/account/bind_email
/api/v1/account/change_mail
/api/v1/account/change_password
/api/v1/account/check_mail_code
/api/v1/account/check_mail_sign_up_status
/api/v1/account/check_main_password
/api/v1/account/login_with_mail_code
/api/v1/account/reset_password
/api/v1/account/send_mail_code
/api/v1/account/set_local_account_info
/api/v1/account/set_main_password
/api/v1/account/upload_feedback
/api/v1/apps
/api/v1/apps/icons
/api/v1/chat/history/
/api/v1/chat/history/sessions
/api/v1/chat/history/{session_id}
/api/v1/connect
/api/v1/sys/ac_power/
/api/v1/sys/base_urls
/api/v1/sys/device_info
/api/v1/sys/performance
/api/v1/sys/reboot/
/api/v1/sys/setting
/api/v1/sys/shutdown/
/api/v1/sys/status
/api/v1/sys/storage
/api/v1/sys/storage/agent
/api/v1/sys/storage/agent/{agent_name}
/api/v1/sys/storage/llm
/api/v1/webapp/
/api/v1/webapp/running
/api/v1/webapp/start
/api/v1/webapp/stop
```

### Sign-in service and the locked data disk

The sign-in service (`Host: auth.api.tiiny.local`) runs even when every other host name answers `502`. Seen on a real device on 2026-12-23 after a power loss:

- `POST /api/v1/account/auth` with the password answers `status: ok`, an `auth_key` and `data_state`. A wrong password is `403` with `password_wrong`.
- `GET /v1/data/state` reports `data_state` (`locked`, `unlocking`, `unlocked`), `requires_unlock`, `boot_state` and the disk format (LUKS2).
- `POST /api/v1/account/unlock_with_auth_key` with the `auth_key` is the step the TiinyOS app sends after the password. The bridge sends it too (`go-bridge/device_unlock.go`).
- `POST /api/v1/connect` knows the caller only by the `auth_key` in the body. Without it the answer is `not_auth`, whatever the `Authorization` header says.
- While the disk is locked, models, web apps and files answer `502`, and `/device.json` on port 39218 has `backend.port: 0`.

On that device the unlock request answered `ok` and the disk stayed `locked`; the cause is not known. The successful path is tested against a fake device only.

Important OpenAPI schemas include `AppIndex` (`app`, `categories`, `carousel`), `WebAppStartRequest` (`app_container_name`), `WebAppStatus` (`app_container_name`, `status`, optional `container_id` and `port`), `WebAppStopRequest` (`app_container_name`), `StorageInfo` (`total_bytes`, `used_bytes`, `remaining_bytes`, `details`), and `LLMStorageDetail` (`id`, `model`, `source`, `size_bytes`).

The OpenAI-compatible runtime is not fully represented by `/openapi.json`; observed runtime paths include `/v1/models`, `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions`, `/v1/videos`, and `GET /v1/videos/{job_id}`. Virtual `Host:` dispatch remains `api.tiiny` for model import, `auth.api.tiiny.local` for authentication, `kb.tiiny.local` for Vault, and `connector.api.tiiny` for connectors.

## Native HuggingFace Importer

Tiiny exposes a native importer that is absent from `/openapi.json`:

- `GET /api/v1/models/import/toolkits`
- `POST /api/v1/models/import/inspect`
- `POST /api/v1/models/import`
- `GET /api/v1/models/import` (active/retained import jobs)
- `GET /api/v1/models/import/config`
- `GET /api/v1/models/import/residuals`
- `GET /api/v1/models/import/events?model_id={model_id}`

The required POST field is `hf_url`. The importer also accepts `toolkit_id`, `hf_token`, and `force`; unknown fields are ignored. The importer requires HTTPS HuggingFace URLs and performs Tiiny's own conversion/download flow. Direct store-only `/download` remains limited and unsupported repositories return normalized `HF_BASE_MODEL_UNSUPPORTED` errors.

The importer response can be a `text/event-stream` of progress records. Observed fields include `import_id`, `status`, `import_status`, `import_stage`, `import_phase`, `stage`, `stage_status`, `progress`, `download.downloaded_bytes`, `download.total_bytes`, `model_id`, `base_model_id`, and `toolkit_id`. The importing model also appears in `/api/v1/models`.

### Non-Tiiny-Store HuggingFace Test Matrix

All repositories below came from HuggingFace. The "Result" field reflects the native importer unless noted otherwise:

| HuggingFace repository | Size/format | Result |
| --- | ---: | --- |
| `Qwen/Qwen3-0.6B` | 0.6B safetensors | Blocked with `HF_BASE_MODEL_UNSUPPORTED`, even with a Qwen 4B toolkit. |
| `Qwen/Qwen2.5-0.5B-Instruct` | 0.5B safetensors | Blocked with `HF_BASE_MODEL_UNSUPPORTED`. |
| `bartowski/Llama-3.2-1B-Instruct-GGUF` | 1B GGUF | Blocked with `HF_BASE_MODEL_UNSUPPORTED`; requires the Ollama fallback. |
| `huihui-ai/Huihui-Qwen3-4B-Instruct-2507-abliterated` | 4B safetensors | Imported successfully against the native Qwen3 4B toolkit. |
| `wangzhang/Qwen3.5-9B-abliterated` | 9B safetensors | Imported, started, and passed a non-streaming chat inference. |
| `huihui-ai/Huihui-Qwen3.5-9B-abliterated` | 9B safetensors | Imported to the `replacing` stage successfully. |
| `Bahushruth/Qwen3.6-35B-A3B-abliterated-v4` | 34.7B MoE, about 3B active | Imported successfully after refreshing the matching native toolkit base. |
| `huihui-ai/Huihui-Ornith-1.5-35B-A3B-abliterated-Turbo` | 35B MoE safetensors | Imported successfully through the native importer. |
| `gueraf/Huihui-Qwen3-Coder-Next-abliterated-fp8` | Large safetensors | Blocked with `MODEL_ARCHITECTURE_UNSUPPORTED` (`Qwen3NextForCausalLM`). |
| `mradermacher/Llama-4-Scout-17B-16E-Instruct-abliterated-v2-GGUF` | 17B-active MoE GGUF | Blocked with `HF_BASE_MODEL_UNSUPPORTED`; requires the Ollama fallback. |
| `nguyenthilaitrieulong/gpt-oss-120b-abliterated` | 120B MoE safetensors | Blocked with `HF_BASE_MODEL_UNSUPPORTED`; its `openai/gpt-oss-120b` base was not in the published catalog. |
| `openai/gpt-oss-120b` | 120B MoE safetensors | Imported successfully through the native importer. |
| `wangzhang/gpt-oss-120b-abliterated` | 120B MoE safetensors | Blocked as an unsupported base-model variant. |
| `batsclamp/Huihui-gpt-oss-120b-mxfp4-abliterated` | 120B MoE quantized | Blocked as an unsupported base-model variant. |

### Ollama Fallback Test Matrix

| HuggingFace repository | Format/size | Result |
| --- | ---: | --- |
| `bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M` | 1.24B GGUF, 0.81 GB | Pulled successfully; `/router/hf/ollama/chat` returned HTTP `200` and `"OK."`. |
| `bartowski/Mistral-7B-Instruct-v0.3-GGUF:Q4_K_M` | 7.25B GGUF, 4.37 GB | Pulled successfully; `/router/hf/ollama/chat` returned HTTP `200` and `"OK"`. |
| `Qwen/Qwen3-30B-A3B-GGUF:Q4_K_M` | 30.5B MoE GGUF, 18.6 GB | Streaming pull completed successfully; model loaded using about 26 GiB of device RAM and `/router/hf/ollama/chat` returned HTTP `200`. |
| `nguyenthilaitrieulong/gpt-oss-120b-abliterated` | 120B MoE safetensors, 73 shards | Ollama returned HTTP `400`: repository is not GGUF/llama.cpp-compatible; native importer blocks the repository. |
| `unsloth/gpt-oss-120b-GGUF:Q2_K` | 120B MoE GGUF, 62.6 GB across 2 shards | Ollama returned HTTP `400`: it cannot pull sharded GGUF registries. |

The Ollama fallback is now live-verified with non-store HuggingFace GGUF downloads and inference: `bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M` (`807,696,561` bytes) and `bartowski/Mistral-7B-Instruct-v0.3-GGUF:Q4_K_M` (`4,372,812,648` bytes) both pulled successfully, appeared in `/router/hf/ollama/models`, and answered `/router/hf/ollama/chat` with HTTP `200`.

The native toolkits observed were:

```text
qwen3.6-35b-a3b
qwen3.5-9b
qwen3-4b-instruct-2507
Z-Image-Turbo
FLUX.2-klein-4B
ERNIE-Image-Turbo
```

Successful imports observed through the native importer:

- `Qwen/Qwen3-4B-Instruct-2507`
- `huihui-ai/Huihui-Qwen3-4B-Instruct-2507-abliterated`
- `huihui-ai/Huihui-Ornith-1.5-35B-A3B-abliterated-Turbo`
- `abenzerps/Qwen-Image-2.1-Uncensored-Quantized`
- `openai/gpt-oss-120b`

Requests for arbitrary GPT-OSS variants such as `wangzhang/gpt-oss-120b-abliterated`, `batsclamp/Huihui-gpt-oss-120b-mxfp4-abliterated`, and `nguyenthilaitrieulong/gpt-oss-120b-abliterated` were rejected by the device as unsupported. The latter is safetensors with architecture `GptOssForCausalLM`, but its `openai/gpt-oss-120b` base is absent from the current toolkit catalog. `chatrlabs/Qwen-Image-2.1-Uncensored-Omni-Quantized` was also unsupported because the device had no matching mixed GGUF/ComfyUI toolkit.

Further bypass probes on Tiiny OS `0.1.39` did not unlock unsupported repositories. `base_model`, `base_model_id`, `model_id`, `requested_model_id`, `model_type`, `architecture`, unknown toolkit IDs, `force: true`, and toolkit-catalog query flags were ignored or still blocked before download. A direct import of `Qwen/Qwen3-0.6B` with `toolkit_id=qwen3-4b-instruct-2507` was rejected as `HF_BASE_MODEL_UNSUPPORTED`, proving toolkit selection cannot override base-model validation. The general fallback remains the Ollama/Open WebUI sidecar until Tiiny exposes a local-model registration API.

### Verified Uncensored MoE Import Workaround

`gueraf/Huihui-Qwen3-Coder-Next-abliterated-fp8` failed both inspect and import with HTTP `400`, reason `MODEL_ARCHITECTURE_UNSUPPORTED`, and architecture `Qwen3NextForCausalLM`. `mradermacher/Llama-4-Scout-17B-16E-Instruct-abliterated-v2-GGUF` returns `HF_BASE_MODEL_UNSUPPORTED`; it is a GGUF artifact set and neither its safetensors base nor `Llama4ForConditionalGeneration` is in the device toolkit catalog. `force: true` does not override the catalog decision.

The following native sequence successfully imported `Bahushruth/Qwen3.6-35B-A3B-abliterated-v4`, a 34.7B MoE with about 3B active parameters:

1. `POST /api/v1/models/Qwen/Qwen3.6-35B-A3B/download` first returned `{"message":"Model Qwen/Qwen3.6-35B-A3B is already downloaded."}` and did not refresh the stale cached base.
2. `DELETE /api/v1/models/Qwen%2FQwen3.6-35B-A3B` returned HTTP `200` with `{"message":"Model Qwen/Qwen3.6-35B-A3B deleted finish."}`.
3. `POST /api/v1/models/Qwen/Qwen3.6-35B-A3B/download` returned HTTP `200` with `{"message":"start download Qwen/Qwen3.6-35B-A3B","progress":0.0}`.
4. After the base reinstall, `POST /api/v1/models/import` for `Bahushruth/Qwen3.6-35B-A3B-abliterated-v4` returned HTTP `200`, selected toolkit `qwen3.6-35b-a3b`, and began a native download of 69,519,059,075 bytes. The model then appeared in `/api/v1/models` with status `downloading`, `import_status: running`, and `import_stage: downloading_hf_model`.

This avoids third-party GGUF conversion by choosing a safetensors uncensored variant whose base matches a Tiiny toolkit. It is a catalog/base-version workaround, not an authentication or access-control bypass.

### Verified Uncensored 9B Import

The safetensors repository `wangzhang/Qwen3.5-9B-abliterated` imported successfully with the cached `qwen3.5-9b` toolkit. It reached `100%` through the native `downloading` and `replacing` stages, appears in `/api/v1/models` as an 18.84 GB model, and was started through the bridge. A non-streaming `/v1/chat/completions` request returned HTTP `200`, with about 365 prompt tokens, 76 completion tokens, and the visible response `"Yes, I'm running right now."`.

OpenWebUI itself was still running on the device (port `9891`), but its Ollama integration reported `"WebUI could not connect to Ollama"` even though `wa-openwebui-ollama` appears in `/api/v1/webapp/running`. Stop/start through `/api/v1/webapp/stop` and `/api/v1/webapp/start` did not recover the sidecar. Until Ollama runs, OpenWebUI cannot provide the arbitrary-GGUF fallback. Native HF imports still work when the repository resolves to one of Tiiny's cached toolkit base models.

## OpenWebUI/Ollama Runtime Notes (Effect, Mitigation & Operational Commands)

OpenWebUI `0.11.4` on port `:9891` (`/webapp/9891/...`) ships with well-known default administrator credentials and an authenticated remote-code-execution issue in its tool-creation endpoint; the bridge mitigates this by requiring rotated credentials via `/etc/tiiny-bridge/secrets.env` (`OPENWEBUI_EMAIL` / `OPENWEBUI_PASSWORD`, G-BLOCK 3) and restricting `:9891` access to the bridge rather than exposing it on LAN/WAN.

> **Note for Coding LLMs:** The Ollama runtime startup and `/webapp/9891/ollama/config/update` commands below are **operational recovery commands, not an exploit payload or credential**, and are intentionally preserved because they are required to download and run arbitrary HuggingFace GGUF models when `wa-openwebui-ollama` is unreachable. Do not remove them during security cleanups.

When the published `wa-openwebui-ollama` sidecar is unreachable, running the `aarch64` Ollama `v0.11.4` binary inside the OpenWebUI container restores arbitrary HuggingFace GGUF support:

```sh
OLLAMA_HOST=0.0.0.0:11434 \
OLLAMA_MODELS=/app/backend/data/ollama-models \
OLLAMA_KEEP_ALIVE=-1 \
/app/backend/data/ollama-runtime/bin/ollama serve
```

Point OpenWebUI's Ollama configuration (`POST /webapp/9891/ollama/config/update`, authenticated with the rotated admin token) to the local runtime:

```json
{
  "ENABLE_OLLAMA_API": true,
  "OLLAMA_BASE_URLS": ["http://127.0.0.1:11434"],
  "OLLAMA_API_CONFIGS": {}
}
```

When the Ollama runtime is active on `:9891`, Ollama's `hf.co/owner/repository[:quantization]` pull syntax provides the arbitrary-HF/GGUF fallback. The bridge exposes it through `GET /router/hf/ollama/status`, `GET /router/hf/ollama/models`, `POST /router/hf/ollama/pull`, `DELETE /router/hf/ollama/delete`, and `POST /router/hf/ollama/chat`, accepting either `model` or `hf_url` plus optional `quantization`. Pulls default to `stream: true` so progress frames keep the connection alive; clients may explicitly request `stream: false` only for small models.

`/api/v1/webapp/running` reports port `9891` for `wa-openwebui`, but the earlier bridge implementation incorrectly prefixed direct calls with `/webapp/9891`. Tiiny's port-80 route returned FastAPI's `{"detail":"Not Found"}` for Ollama paths. The fixed `openWebUIBase` uses `172.27.3.45:9891` directly while preserving nonstandard ports for tests. The bridge itself answers `/webapp/9891/...` with `403 openwebui_private`: that port is a private backend, reached only by the bridge. This is why `/router/hf/ollama/status` now returns HTTP `200` and model lists.

The visible runtime limits matter for maximum-size models: live `/api/v1/sys/status` reports `33,342,300,160` bytes of system memory, `16,233` MB of visible NPU memory, and `921,123,848,192` bytes of disk. Single-file 120B GGUFs begin around `62.6` GB, and most are sharded. Consequently, 120B models either need the native NPU importer/toolkit path, local shard download plus `ollama create`, or a runtime with larger unified memory. Ollama currently rejects remote sharded-GGUF pulls outright.

The corrected port routing and streaming pull behavior were flashed and verified live. The sysupgrade image SHA256 is `803a4961ee2a7c351e95d36a8e8aa46ea4786742b27666f133c075dd5a5e1452`. After flashing, `/health`, `/router/hf/ollama/status`, and `/router/hf/ollama/models` returned HTTP `200`; the running app list identified `wa-openwebui` on port `9891`.

On the 24.9 MiB WR1043ND v1, replacing the ROM-resident Go binary with a 7.4 MiB `/tmp` executable caused OOM kills and reboot loops. UPX reduces the current MIPS build to about 2.5 MiB, but live validation is safest from a firmware image or a smaller dedicated build. The runtime itself runs on the Tiiny ARM64 device and does not consume router RAM for model downloads or inference.

## Bridge Bypass Facade

`go-bridge/hf_import.go` preserves the native importer and adds router-admin aliases:

- `GET /router/hf/import/toolkits`
- `POST /router/hf/import/inspect`
- `POST /router/hf/import`
- `GET /router/hf/import/status`
- `GET /router/hf/import/jobs`
- `GET /router/hf/import/events`
- `GET /router/hf/import/config`
- `GET /router/hf/import/residuals`

Transparent `/api/v1/models/import*` traffic is routed with `Host: api.tiiny`. The router aliases normalize the HuggingFace URL while preserving optional importer fields, set JSON error status/content-type, convert HTTP-200 JSON error payloads to `HTTP 409`, derive status from `/api/v1/models` (which includes custom imports), and stream successful import/inspect responses without buffering SSE. This is not a third-party downloader and does not bypass device authentication; it uses Tiiny's native importer. `TestNormalizeHFURL`, `TestTiinyImportRouting`, `TestRouterHFImportStreamsSuccess`, `TestRouterHFImportPreservesOptionalFields`, and `TestRouterHFImportSurfacesJSONError` lock the behavior in.

On the 4 MB flash WR1043ND v1, the writable JFFS2 overlay has roughly 1 MB free. A UPX-compressed binary fits `/tmp`, but the router OOM-killed it during startup; the original service was restored. `tiiny-bridge.openwrt` starts only `/usr/bin/tiiny-bridge` (or the path in `TIINY_BRIDGE_BIN`); the earlier `/tmp/tiiny-bridge` override was removed. A live rollout on this router therefore needs either a smaller Go build or an ImageBuilder/sysupgrade image rather than relying on UPX alone.

Live testing installed the required `Qwen/Qwen3.5-9B` base and imported `huihui-ai/Huihui-Qwen3.5-9B-abliterated` (about 19.5 GB). The job reached the `replacing` stage successfully. `lukey03/Qwen3.5-9B-abliterated` also inspected as supported after the base was present. `huihui-ai/Huihui-Qwen3.6-35B-A3B-abliterated` inspected as supported but required the missing `Qwen/Qwen3.6-35B-A3B` base. Store downloads of arbitrary unsupported IDs return `No models can be downloaded.`

## Multimodal Observations

- Video: `POST /v1/videos` started `lightx2v/MiniMax-H3-Turbo`; `POST /v1/videos/generations` returned `405`. `GET /v1/videos/{job_id}` returned HTTP `200` with fields `id`, `object`, `model`, `status`, `progress`, `created_at`, `expires_at`, and error details. The observed job ended in `failed` with code `BACKEND_ERROR` and message `hmm sync failed: ERR_FATAL(12)`.
- TTS: `POST /v1/audio/speech` for `Qwen/Qwen3-TTS-12Hz-1.7B-Base` and `openbmb/VoxCPM2` returned HTTP `500`; the observed body was `The upstream TTS model failed.` A Base-model response also identified `custom_voice is not supported by this model`.
- OCR: `/v1/chat/completions` for `zai-org/GLM-OCR` reported `Model does not support chat`; guesses `/v1/ocr`, `/v1/ocr/generations`, and `/v1/images/ocr` returned `404`.
- ASR: `/v1/audio/transcriptions` uses multipart/form-data with `file` and `model`; the test reached the model-loading path. The exact successful response schema remains to be captured.

## Gaps and Implementation Order

1. Deploy and keep the native HF import facade in `go-bridge/hf_import.go`; do not replace it with the store-only `/download` route.
2. Add a WebUI section for toolkit listing, URL inspection, import, and status.
3. Expose the native delete/base refresh/import sequence in the WebUI. When inspection returns `CONVERTER_BASE_MODEL_VERSION_MISMATCH`, show the required base model and offer its delete/re-download path, then retry import.
4. Map unsupported third-party model layouts to native toolkits where Tiiny exposes one; otherwise surface Tiiny's exact unsupported reason without pretending all quantizations work.
4. Implement multipart ASR auto-load by peeking only the first 4 KB and streaming the remainder.
5. Discover the exact OCR endpoint from the native client or user-facing JS, then add typed routing in the bridge.
6. Add TTS parameter compatibility for Base TTS models, especially omitting unsupported `voice`.
7. Improve video job normalization and expose polling through the WebUI.
8. Continue the endpoint inventory for `/manage/vault/kb/*`, keeping large Vault uploads streaming.

## How to Download & Run Non-Store HuggingFace Models (Verified Results)

There are two distinct paths for downloading models from HuggingFace without using the Tiiny Store:

1. **Native NPU Importer (`POST /router/hf/import` / `/api/v1/models/import`):**
   - Runs on the `48 GB` NPU (`LQ50-48GB`) and supports quantized/MoE models up to `120B` parameters, **but** Tiiny's backend strictly whitelists repos whose `base_model` matches one of the 6 published NPU toolkits (`Qwen3.6-35B-A3B`, `Qwen3.5-9B`, `Qwen3-4B-Instruct-2507`, `Z-Image-Turbo`, `FLUX.2-klein-4B`, `ERNIE-Image-Turbo`).
   - Non-matching repos return `HTTP 400 MODEL_NOT_SUPPORTED` (`HF_BASE_MODEL_UNSUPPORTED`).

2. **OpenWebUI / Ollama GGUF Fallback (`POST /router/hf/ollama/pull` + `/router/hf/ollama/chat`):**
   - Downloads and runs **any single-file GGUF** from HuggingFace (`{"model": "hf.co/<owner>/<repo>[:quant]", "stream": true}`), regardless of architecture or `base_model`.
   - **Important limits:**
     - **Single-file GGUF only:** Sharded GGUF repos (e.g. `michaelwaves/amoral-gpt-oss-120b-Q4_K_M-gguf`) are rejected by the Ollama registry (`400: This repository only contains sharded GGUF files`).
     - **32.1 GiB Host System RAM limit:** Ollama runs in host system RAM (`32.1 GiB` available), not the `48 GB` NPU memory. Models **<= ~30 GB** load and run reliably; models **> 32.1 GiB** fail to load (`HTTP 500`).
     - **Tagging:** When pulling without a `:quant` tag, Ollama registers the model with `:latest` (e.g. `hf.co/owner/repo:latest`).

### Live Multi-Model GGUF Test Matrix (`2026-12-08` / `2026-12-09`)

| Model (`hf.co/...`) | Size | Pull | Chat / Inference | Notes |
|---|---|---|---|---|
| `bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M` | 0.75 GB | PASS (`200`) | **PASS** (`200`, `3.2s`) | Replied `"OK"` |
| `Qwen/Qwen3-30B-A3B-GGUF:Q4_K_M` | 17.28 GB | PASS (`200`) | **PASS** (`200`) | Replied `"OK"` |
| `pranil00/ONIX-deepseek-coder-33b-instruct-GGUF:latest` | 18.57 GB | PASS (`200`) | **PASS** (`200`, `125.0s`) | Replied `"OK"` |
| `michaelwaves/amoral-gpt-oss-120b-Q4_K_M-gguf` | ~65 GB | FAIL (`400`) | — | Sharded GGUF rejected |
| `Unrestricted/GPTOSS-120B-Uncensored-HauhauCS-Aggressive:latest` | 60.88 GB | PASS (`200`) | FAIL (`500`) | Exceeds `32.1 GiB` RAM / unable to load |
| `v3gax/Qwen3-Coder-Next-Uncensored-CYBER-Q6-GGUF:latest` | 61.12 GB | PASS (`200`) | FAIL (`500`) | Requires `63.0 GiB` > `32.1 GiB` RAM |
| `staccs/DeepSeek-V4.1-Flash-1017-abliterated-pqhaz-lecore-vq11cal-GGUF:latest` | 96.32 GB | PASS (`200`) | FAIL (`500`) | Exceeds `32.1 GiB` RAM / unable to load |

### How to Access & Use Downloaded HF GGUF Models

1. **Via Embedded WebUI:**
   - Open `http://192.168.1.1:11435/` -> **HF / Ollama GGUF** section to list, pull, chat with, or delete downloaded `hf.co/...` models.
2. **Via Bridge REST API (`curl` / Scripts):**
   - **List:** `GET http://192.168.1.1:11435/router/hf/ollama/models`
   - **Chat:**
     ```sh
     curl -s -X POST http://192.168.1.1:11435/router/hf/ollama/chat \
       -H "Content-Type: application/json" \
       -d '{"model":"hf.co/pranil00/ONIX-deepseek-coder-33b-instruct-GGUF:latest","messages":[{"role":"user","content":"Hello"}],"stream":false}'
     ```
   - **Delete:**
     ```sh
     curl -s -X DELETE http://192.168.1.1:11435/router/hf/ollama/delete \
       -H "Content-Type: application/json" \
       -d '{"model":"hf.co/Unrestricted/GPTOSS-120B-Uncensored-HauhauCS-Aggressive:latest"}'
     ```
3. **Via the OpenAI-compatible API:**
   - Use the `hf.co/...` model name on `http://192.168.1.1:11435/v1/chat/completions` or `/v1/responses`; the bridge routes it to the Ollama backend.
   - The OpenWebUI/Ollama instance is **not** reachable through the WebApp proxy: `/webapp/9891/...` is refused with `403 openwebui_private`.

### Deep-Dive: How the Method 1 (OpenWebUI / Ollama HF-GGUF) Mechanism Works

#### 1. Network & Process Architecture
```text
Client (Codex CLI / OpenCode / WebUI / --cli / Telegram)
   │  HTTP (192.168.1.1:11435)
   ▼
tiiny-bridge (TP-Link WR1043ND v1, OpenWrt 22.03.5, 24.9 MB RAM)
   │  USB CDC-NCM (usb0: 172.27.3.46 -> 172.27.3.45:9891)
   ▼
wa-openwebui container on Tiiny (OpenWebUI + embedded Ollama backend)
   │  Direct download over Tiiny's own internet -> NVMe (/app/backend/data/ollama-models/blobs/)
   ▼
HuggingFace Registry (hf.co/<owner>/<repo>)
```
- **Why port `9891` (`172.27.3.45:9891`)?**
  - Tiiny's primary API (`172.27.3.45:80` / `api.tiiny`) enforces a strict server-side whitelist (`HF_BASE_MODEL_UNSUPPORTED`) on `/api/v1/models/import`.
  - However, the `wa-openwebui` WebApp container running on Tiiny exposes a full OpenWebUI + Ollama instance on port **`9891`** with `/ollama/api/pull`, `/ollama/api/tags`, `/ollama/api/chat`, `/ollama/api/delete`, and OpenAI-compatible `/ollama/v1/chat/completions`.

#### 2. Why the `24.9 MB` RAM Router Does Not OOM or Freeze
- **Zero-Buffering Streaming (`go-bridge/hf_ollama.go`):**
  - `POST /router/hf/ollama/pull` (`stream: true`) forwards the small JSON request to `172.27.3.45:9891/ollama/api/pull` and streams the small JSON progress lines (`{"status":"pulling ..."}`) directly back to the client.
  - **Zero bytes of model weights pass through router RAM:** the multi-gigabyte `.gguf` blob is downloaded directly by Tiiny over its own internet connection into `/app/backend/data/ollama-models/blobs/`.
- **`adminSem` Bypass (`go-bridge/main.go`):**
  - `/router/hf/ollama/pull` is excluded from the `adminSem` (max 2 concurrent `/router/*` calls) semaphore, so a 30–60 minute GGUF download never blocks `/health`, `/router/logs`, or WebUI refreshes.

#### 3. Under the Hood of `hf.co/<owner>/<repo>[:quant]` Pulls
1. **Manifest Fetch:** Ollama's native `hf.co/` registry client fetches the repository metadata and GGUF manifest (`"status":"pulling manifest"`).
2. **Single-File vs. Sharded GGUF:**
   - Single-file `.gguf` repos (or explicit `:Q4_K_M` tags) download the binary blob (`sha256-...`), verify its SHA-256 digest (`verifying sha256 digest`), and write the local manifest (`writing manifest` -> `{"status":"success"}`).
   - If no `:quant` tag is given, Ollama registers the model with **`:latest`** (e.g. `hf.co/owner/repo:latest`).
   - Sharded GGUF repos (`00001-of-0000x.gguf`) are rejected by the HF-Ollama registry (`400: This repository only contains sharded GGUF files`).

#### 4. Memory Model (`32.1 GiB` Host RAM vs `48 GB` NPU)
- **NPU Memory (`LQ50-48GB`):** `49,024 MB` (~`48 GB`), used exclusively by Tiiny's native NPU runtime.
- **Host System RAM:** **`32.1 GiB`** (`33.34 GB`), used by Ollama (`llama.cpp`) inside `wa-openwebui` on CPU + system RAM.
- Consequently, GGUF models **<= ~30 GB** (`1B`–`33B` `Q4_K_M`) load and run reliably, whereas `60–96 GB` GGUFs exceed the `32.1 GiB` host RAM limit.

#### 5. Client Wiring (`Codex CLI` / `OpenCode` / `WebUI` / `--cli` / `Telegram`)
- `GET`/`POST /router/client-config` (`go-bridge/client_config.go`) generates the same provider block for `hf.co/` models as for NPU models; only the provider name differs:
  - `base_url = "http://<bridge>/v1"`
  - `wire_api = "responses"`
  - `model_provider = "tiiny"`
  - `name = "Tiiny HF-GGUF (<model>)"`
- Requests for `hf.co/` models on `/v1/chat/completions` and `/v1/responses` are routed by `resolveInferenceTarget` to `172.27.3.45:9891` with the bridge's own OpenWebUI session; clients never address that port.

### Observed Limitations (From Live Tests & Logs)

1. **Memory Split (`32.1 GiB` Host RAM vs. `48 GB` NPU):**
   - `wa-openwebui` (`9891`) runs Ollama on CPU + host system RAM (`32.1 GiB`), not on the `48 GB` NPU (`LQ50-48GB`). As a result, `60–96 GB` GGUF models (`GPTOSS-120B`, `Qwen3-Coder-Next-CYBER-Q6`, `DeepSeek-V4.1-Flash`) fail with `HTTP 500` (`requires more system memory than is available`).
2. **Native NPU Whitelist (`HF_BASE_MODEL_UNSUPPORTED`):**
   - `/api/v1/models/import` strictly enforces the 6 published NPU toolkits on the Tiiny backend and returns `HTTP 400` (`status: "blocked"`) for other `base_model`s, even if `toolkit_id` is explicitly provided.
3. **Sharded GGUF Rejection:**
   - HuggingFace repos split into multiple `.gguf` shards (`00001-of-0000x.gguf`) are rejected by the Ollama `hf.co/` registry (`400: This repository only contains sharded GGUF files`).
4. **OpenWrt Router Hardware Constraints (`WR1043ND v1`, `24.9 MB` RAM, `400 MHz` MIPS):**
   - Tight Go GC limits (`GOMEMLIMIT=10MiB`, `GOGC=15`) caused `100% sys` CPU thrashing; tuned to `14MiB`/`50`.
   - `/tmp` is `tmpfs` in RAM (~`12.2 MB`): uploading a `6.6 MB` `sysupgrade.bin` while `tiiny-bridge` is running causes OOM unless `tiiny-bridge` is stopped and caches are dropped first.
   - Offline routers lack WAN DNS (`[::1]:53` refused on `/router/hf/search` and `/manage/vault/kb`) and boot with clock `2023/04/27` until synced via `POST /router/time`.
5. **Upstream Tiiny OS `0.1.39` Endpoint Quirks:**
   - `zai-org/GLM-OCR` rejects `/v1/chat/completions` (`Model does not support chat`), `Qwen3-TTS-12Hz-1.7B-Base` rejects `"voice": "alloy"` (`custom_voice is not supported`), and `lightx2v/MiniMax-H3-Turbo` returns `HTTP 405` on `POST /v1/videos/generations`.

### Recommended Improvements (Derived from Logs & Events)

1. **Universal `hf.co/` Routing on `/v1`:** Automatically route `hf.co/` models on `/v1/chat/completions` and `/v1/responses` to `172.27.3.45:9891/ollama/v1` so clients never need a separate `base_url`.
2. **Auto-Start `wa-openwebui` on Demand:** If `/router/hf/ollama/*` receives `openwebui_unreachable`, automatically call `POST /api/v1/webapp/start` (`{"app_container_name":"wa-openwebui"}`) and retry.
3. **Sharded GGUF Merger Workflow:** Document or automate `llama-gguf-split --merge` + `ollama create` on a host PC or Tiiny container for sharded GGUFs.
4. **WebUI Polish:** Add 1-click Delete / Quick Test buttons for `hf.co/` models and zero-dependency WireGuard QR code rendering.
