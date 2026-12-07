---
name: tiiny-client-setup
description: Configure OpenAI Codex CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesses, and community Tiiny tools (tiiny-remote, tiiny-control-panel, tiinyos-linux) to work through tiiny-bridge.
---

# Tiiny Client & Harness Setup

## 1. OpenAI Codex CLI
Avoid `modelProviderNotConfigured` (`-32600`) in Codex TUI `model/list` by registering `[model_providers.tiiny_bridge]` in `~/.codex/config.toml` (see `codex-config.example.toml`):
- Set `base_url = "http://<bridge-host>:11435/v1"`
- Set `wire_api = "responses"` (handled by the bridge's `translate` adapter)
- Set `stream_idle_timeout_ms = 240000` to match Tiiny's 240s inference timeout.

## 2. DeepSeek / OpenAI / Anthropic / Ollama Harnesses
- **OpenAI / DeepSeek-compatible**: point `OPENAI_BASE_URL` to `http://<bridge-host>:11435/v1` and set `model` to a loaded Tiiny model (e.g. `Qwen/Qwen3-Coder-Next`).
- **Anthropic-compatible**: point `ANTHROPIC_BASE_URL` to `http://<bridge-host>:11435/anthropic`.
- **Ollama-compatible**: point `OLLAMA_HOST` to `http://<bridge-host>:11435/ollama`.

## 3. Community Tiiny Apps (`tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`)
These apps expect direct L3 reachability to Tiiny's USB IP (ports `80` and `39218`):
- **WireGuard**: enable forwarding between `wg0` and `usb0` on the router.
- **Tailscale**: run `tailscale up --advertise-routes=<usb-subnet> --accept-dns=false` and approve the subnet route.
