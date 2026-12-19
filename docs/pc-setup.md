# tiiny-bridge on your PC

> **Gyors kezdés (magyarul)**
>
> A repó gyökeréből, egy paranccsal (felépíti a binárist, átmásolja a router tokenjét, beállítja a Claude Code MCP-t):
>
> ```sh
> scripts/install-pc.sh --router root@192.168.1.1
> ```
>
> Előtte nézd meg, mit csinálna: `scripts/install-pc.sh --dry-run`. Utána próbáld ki:
> `tiiny-bridge --cli --url http://192.168.1.1:11435 health`.
> Claude Code-ban `/mcp` → *Reconnect* a `tiiny` szerveren. Eltávolítás: `scripts/install-pc.sh --uninstall`.

A Linux PC uses tiiny-bridge in one of two ways:

- **Mode A, client of the router (the usual case).** The bridge runs on the router, the Tiiny is on the router's USB. The PC has the `tiiny-bridge` binary only as a client: the `--cli` commands, the MCP entry for Claude Code and other MCP clients, the optional local-mode hook, and environment settings for Codex, Claude Code and other OpenAI or Anthropic clients.
- **Mode B, bridge on the PC.** The Tiiny is plugged into the PC's USB and the bridge itself runs on the PC, on `127.0.0.1:11435`. Everything from mode A then works against `127.0.0.1`. For a simple one-computer Linux install with no router, use [tiiny-bridge-local](local-only.md): `scripts/install-local.sh`.

## One-computer Linux install (`tiiny-bridge-local`)

For one Linux PC with the Tiiny on its USB and no router or second computer:

```sh
scripts/install-local.sh --device-ip 172.27.3.45 --start
scripts/install-local.sh --dry-run             # print the steps first
tiiny-bridge-local status
tiiny-bridge-local web                         # http://127.0.0.1:11435/
```

It builds and installs `tiiny-bridge-local` in `~/.local/libexec`, the `tiiny-bridge-local` manager in `~/.local/bin`, settings in `~/.config/tiiny-bridge/local.env`, state under `~/.local/state/tiiny-bridge` (via `TIINY_STATE_DIR`), and a systemd user unit. The bridge listens on loopback only and needs no bridge token. Build a binary directly with `scripts/build-local.sh` (`dist/tiiny-bridge-local`).

The full guide is [docs/local-only.md](local-only.md). The offline installer test is `scripts/test-install-local.sh` (stub `go` and `systemctl`, so it builds nothing and touches no service); `scripts/verify.sh` runs it.

## Install with the script

From the repository root:

```sh
scripts/install-pc.sh                       # mode A; asks before copying the token
scripts/install-pc.sh --router root@192.168.1.1 --hook   # non-interactive, with the hook
scripts/install-pc.sh --local-bridge --start             # mode B
scripts/install-pc.sh --dry-run             # print every step, change nothing
```

What it does (it is safe to run again):

1. **Builds** `tiiny-bridge` for this PC from the repository: with the local `go` when it is at least the version in `go-bridge/go.mod`, else in the pinned `docker.io/library/golang:1.22-alpine` container with podman or docker. It installs the binary into `~/.local/bin/tiiny-bridge` (`--prefix DIR` to change) and warns when that directory is not on `PATH`.
2. **Token.** When `~/.config/tiiny-bridge/token` is missing it copies the router's `BRIDGE_AUTH_TOKEN` over ssh (`--router USER@HOST`, default `root@192.168.1.1`), or from `--token-file PATH`. The file is written with mode 0600 and no trailing newline; the token is never printed and never put on a command line. On a terminal it asks first; in a non-interactive run it copies only when `--router` or `--token-file` was given. `--no-token` skips this step. An existing token file is kept.
3. **MCP.** Runs `tiiny-bridge --cli mcp-sync` (with `--url URL` if given), which finds the bridge and writes the `tiiny` entry into Claude Code's user scope. With `--hook` it also runs `mcp-sync --install-hook`; on a terminal it asks, otherwise the default is no. `--no-mcp` skips this step. A failing mcp-sync (bridge not reachable) is a warning, not an error.
4. **Mode B** (`--local-bridge`): see [below](#mode-b-the-bridge-on-this-pc).
5. Prints what was installed where and the next command to try.

`scripts/install-pc.sh --help` lists every option. The script is tested offline by `scripts/test-install-pc.sh` (part of `scripts/verify.sh` and CI).

## Manual install

```sh
cd go-bridge
CGO_ENABLED=0 go build -ldflags="-s -w" -o ~/.local/bin/tiiny-bridge .
mkdir -p ~/.config/tiiny-bridge && chmod 700 ~/.config/tiiny-bridge
ssh root@192.168.1.1 "sed -n 's/^BRIDGE_AUTH_TOKEN=\"\{0,1\}\([^\"]*\)\"\{0,1\}$/\1/p' /etc/tiiny-bridge/secrets.env" > ~/.config/tiiny-bridge/token && chmod 600 ~/.config/tiiny-bridge/token
tiiny-bridge --cli mcp-sync
tiiny-bridge --cli mcp-sync --install-hook   # optional
```

`tiiny-bridge cli <command>` and `tiiny-bridge --cli <command>` are the same.

## Which token goes where

| Reader | Where it takes the token from |
|---|---|
| `tiiny-bridge --cli ...` | `--token-file F`, else `BRIDGE_AUTH_TOKEN`, else `~/.config/tiiny-bridge/token` (refused if group or others can read it). `--token` works but shows the token in the process list. |
| `mcp-sync` | the same, plus its own `--token-file`; it stores only the token's SHA-256 in `~/.config/tiiny-bridge/mcp-sync.json` |
| Codex (`client-config codex`) | the variable named by `env_key` in `~/.codex/config.toml`, which the bridge sets to `TIINY_API_KEY` when it requires a token |
| Local-mode hook | `TIINY_API_KEY`, from the environment only |
| Claude Code via `--settings ~/.claude/tiiny.json` | `ANTHROPIC_AUTH_TOKEN` |
| Generic OpenAI clients | usually `OPENAI_API_KEY` |

The CLI's bridge URL is `--url`, else `TIINY_BRIDGE_URL`, else `http://127.0.0.1:11435`. In mode A set it once: `export TIINY_BRIDGE_URL=http://192.168.1.1:11435`. (`mcp-sync` probes the router by itself.)

## Everyday use

### CLI

```sh
tiiny-bridge --cli health             # is the bridge up, is the Tiiny reachable
tiiny-bridge --cli models             # models on the Tiiny
tiiny-bridge --cli hf-models          # pulled hf.co models
tiiny-bridge --cli hf-pull hf.co/<owner>/<repo>:<quant>   # exact name; --skip-preflight to skip the size check
tiiny-bridge --cli hf-del hf.co/<owner>/<repo>:<quant>
tiiny-bridge --cli hf-ps                      # hf.co models loaded in the Tiiny's RAM
tiiny-bridge --cli hf-mem                     # Tiiny RAM and what the bridge could free
tiiny-bridge --cli hf-load hf.co/<owner>/<repo>:<quant> 2h   # load and keep it 2 h
tiiny-bridge --cli hf-unload --all            # free the RAM of every hf.co model
tiiny-bridge --cli stats --days 7
tiiny-bridge --cli logs [filter]
tiiny-bridge --cli help               # every command
```

### MCP in Claude Code

`mcp-sync` keeps the `tiiny` entry current (URL and token); see [Always-fresh MCP config](../go-bridge/mcp-setup.md#always-fresh-mcp-config) for the probe order, scopes and `--print` for other clients. After it changes the entry, run `/mcp` in Claude Code and reconnect `tiiny`. The hook (`mcp-sync --install-hook`) runs it at every Claude Code session start; `--uninstall-hook` removes it.

Tools include `tiiny_chat` (send a prompt to the local model), `tiiny_hf_pull` and `tiiny_hf_delete` (admin token only), plus health, stats and model tools; the full list and which token may call which is in [go-bridge/mcp-setup.md](../go-bridge/mcp-setup.md).

### Codex, Claude Code and other clients

- **Codex:** `tiiny-bridge --cli client-config codex [model]` prints the `config.toml` provider block; then `export TIINY_API_KEY="$(cat ~/.config/tiiny-bridge/token)"` in the shell that starts Codex.
- **Claude Code against the local model, OpenAI and Anthropic clients:** [skills/tiiny-client-setup/SKILL.md](../skills/tiiny-client-setup/SKILL.md) and [go-bridge/agents-setup.md](../go-bridge/agents-setup.md).
- **Local-mode hook** (answer prompts of one project with the Tiiny): [go-bridge/local-mode.md](../go-bridge/local-mode.md).
- **PC runner** (let the bridge run fixed commands on this PC): [docs/pc-runner.md](pc-runner.md).

## Mode B: the bridge on this PC

`scripts/install-pc.sh --local-bridge [--start]` writes:

- `~/.config/tiiny-bridge/env` (mode 0600, kept if present): a commented template with `BRIDGE_LISTEN=127.0.0.1:11435` and `TIINY_OPENAI_UPSTREAM=http://openai.api.tiiny/v1`, the same names as `/etc/tiiny-bridge.env` of [go-bridge/tiiny-bridge.service](../go-bridge/tiiny-bridge.service). No secret is written. `openai.api.tiiny` must resolve to the Tiiny's USB address, or put that address into `TIINY_OPENAI_UPSTREAM` (see [go-bridge/tiiny-interfaces.md](../go-bridge/tiiny-interfaces.md)). All settings: [docs/CONFIGURATION.md](CONFIGURATION.md).
- `~/.config/systemd/user/tiiny-bridge.service`, running the installed binary with that env file. `--start` enables and starts it; otherwise `systemctl --user enable --now tiiny-bridge.service`.

A user service reaches the Tiiny over the USB network link like any program. Features that keep state under `/etc/tiiny-bridge` (for example the OpenWebUI account used for `hf.co` pulls) need the system unit instead; the script prints these steps:

```sh
sudo install -m 0755 ~/.local/bin/tiiny-bridge /usr/local/bin/tiiny-bridge
sudo install -m 0644 go-bridge/tiiny-bridge.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now tiiny-bridge
```

To serve the LAN, set `BRIDGE_AUTH_TOKEN` and `BRIDGE_LISTEN=0.0.0.0:11435`; the bridge refuses a non-loopback address without a token.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `401` / `token rejected` | No or wrong token. Check `~/.config/tiiny-bridge/token` (mode 0600, same value as `BRIDGE_AUTH_TOKEN` on the router); copy it again with `scripts/install-pc.sh --router root@192.168.1.1` after deleting the old file. |
| `... is readable by others; run: chmod 600 ...` | `chmod 600 ~/.config/tiiny-bridge/token` |
| CLI talks to `127.0.0.1` in mode A | Set `TIINY_BRIDGE_URL` or `--url`. |
| First call slow or times out | The router is small and the Tiiny loads the model on the first request; retry, and check `tiiny-bridge --cli health`. |
| `503 router_offline` on HuggingFace search | Search needs router internet; pull by exact name instead. |
| `hf.co` pull fails | The bridge needs the Tiiny's OpenWebUI account: [docs/hf-models-openwebui.md](hf-models-openwebui.md). |
| MCP tools missing in Claude Code | `tiiny-bridge --cli mcp-sync`, then `/mcp` and reconnect `tiiny`. |

## Uninstall

```sh
scripts/install-pc.sh --uninstall           # binary, hook, user unit; keeps the token
scripts/install-pc.sh --uninstall --purge   # also the token, env file and mcp-sync.json
claude mcp remove tiiny -s user             # the Claude Code entry, if you want it gone
```
