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

OpenWebUI remains reachable through `/webapp/9891/...`, but its Ollama integration reports `"WebUI could not connect to Ollama"` even though `wa-openwebui-ollama` appears in `/api/v1/webapp/running`. Stop/start through `/api/v1/webapp/stop` and `/api/v1/webapp/start` did not recover the sidecar. Until Ollama runs, OpenWebUI cannot provide the arbitrary-GGUF fallback. Native HF imports still work when the repository resolves to one of Tiiny's cached toolkit base models.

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

On the 4 MB flash WR1043ND v1, the writable JFFS2 overlay has roughly 1 MB free. A UPX-compressed binary fits `/tmp`, but the router OOM-killed it during startup; the original service was restored. `tiiny-bridge.openwrt` now safely prefers `/tmp/tiiny-bridge` when present and falls back to `/usr/bin/tiiny-bridge`. A live rollout on this router therefore needs either a smaller Go build or an ImageBuilder/sysupgrade image rather than relying on UPX alone.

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
