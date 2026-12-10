# PC runner

The PC runner lets an MCP client or an agent on the bridge run a few fixed commands on your PC, such as `go test ./...` or `git status --short`. It is a mode of the same `tiiny-bridge` binary, started on the PC with `tiiny-bridge cli runner`. It is off unless you start it.

**This is remote code execution on your PC, by design.** Read [Risks](#risks) before you turn it on.

## How it works

- The runner listens on one LAN IP of the PC and serves a small MCP endpoint, `POST /mcp`.
- Each configured command becomes one tool, `cmd_<id>`. The tool takes no arguments: the exact argv comes only from the runner's config file on the PC. Nothing the model sends is passed to the command, and no shell sees the argv.
- The bridge registers the runner as an external MCP server on the LAN. Its tools then appear on the bridge's own `/mcp` as `ext_<server>__cmd_<id>`, for example `ext_pc__cmd_go_test`, behind every bridge gate (admin only, audit, job approval).
- The router never runs a command for a client. The runner code is not in the router (MIPS) build at all, and `scripts/verify.sh` fails if it is. The runner also refuses to start on any system that has `/etc/openwrt_release`.

## Setup on the PC

1. Give the PC a fixed LAN address, for example a DHCP reservation on the router for `192.168.1.50`.
2. Create a token of at least 32 bytes in a file only you can read:

   ```sh
   mkdir -p ~/.config/tiiny-bridge
   (umask 077; head -c 32 /dev/urandom | base64 > ~/.config/tiiny-bridge/runner.token)
   ```

   Instead of a file you can set `TIINY_RUNNER_TOKEN` in the runner's environment. The token is never passed to the commands.
3. Write `~/.config/tiiny-bridge/runner.json` and `chmod 600` it:

   ```json
   {
     "listen": "192.168.1.50:9895",
     "allow_from": ["192.168.1.1"],
     "token_file": "~/.config/tiiny-bridge/runner.token",
     "dir": "/home/you/proj",
     "env_allow": ["PATH", "HOME", "GOCACHE"],
     "commands": [
       {"id": "go_test", "argv": ["go", "test", "./..."], "safe": false, "timeout_sec": 300},
       {"id": "git_status", "argv": ["git", "status", "--short"], "safe": true}
     ]
   }
   ```

4. Start it in a terminal (the default approval mode asks on this terminal):

   ```sh
   tiiny-bridge cli runner --config ~/.config/tiiny-bridge/runner.json
   ```

   Stop it with Ctrl+C. Stopping kills a running command and all its child processes.

## Config reference

| Field | Flag | Meaning |
|---|---|---|
| `listen` | `--listen` | One literal `IP:port` of the PC. A wildcard (`0.0.0.0`, `::`, an empty host), a host name and port `9891` are refused. |
| `allow_from` | `--allow-from` (comma-separated) | Caller IPs allowed to connect: normally the router's LAN IP. Required unless `listen` is a loopback address, which then accepts only loopback callers. |
| `token_file` | `--token-file` | File with the token, readable only by its owner. Without it, `TIINY_RUNNER_TOKEN` is used. |
| `dir` | none | The directory every command runs in. Symlinks are resolved at start; it must exist and must not be `/`, `$HOME` or a parent of `$HOME`. |
| `env_allow` | none | Names of the runner's environment variables copied to the commands. Nothing else is passed. `TIINY_RUNNER_TOKEN` is refused, so a command never sees the runner token. |
| `commands` | none | 1 to 16 commands. `id` matches `^[a-z][a-z0-9_]{0,23}$`; `argv` holds 1 to 32 elements of at most 512 bytes; `timeout_sec` is 1 to 600 (default 60); `safe` (default false) skips the approval. |
| none | `--config` | The config file, default `~/.config/tiiny-bridge/runner.json`. It must not be group- or world-writable and at most 16 KiB. Unknown fields are refused. |
| none | `--approve` | `tty` (default), `deny` or `bridge`; see [Approval modes](#approval-modes). |

`argv[0]` is looked up in `PATH` once at start; a relative path with a slash, such as `./scripts/check.sh`, is taken relative to `dir`. The runner refuses to start, with exit code 2 and a message, on any problem above. There is no flag that skips a check.

Every command runs with stdin from `/dev/null`, in its own process group. The timeout kills the whole group. Output (stdout and stderr together) is capped at 16 KiB, followed by `exit: N`. Only one command runs at a time; a second call answers `busy`.

## Approval modes

- `--approve=tty` (default): a command not marked `safe` shows its exact argv and directory on the runner's terminal and waits 60 s for `y`. No terminal (for example under systemd), any other answer or the timeout refuses it.
- `--approve=deny`: every command not marked `safe` is refused.
- `--approve=bridge`: the runner trusts the bridge's admin gate and its durable job approval, and runs every configured command without asking. Use it only for unattended agent jobs, and only with commands you would run unattended. It is weaker than `tty`.

Commands marked `safe` always run without a prompt. The bridge sees `safe` as `readOnlyHint` and shows it only as a suggestion: whether a tool needs job approval on the bridge is decided by the bridge's own pin settings, so the bridge can narrow but never widen what the runner allows.

The runner writes one line per call to its stderr: the time, the command id, who approved it (`safe`, `tty`, `bridge` or `refused`), the exit code and the duration. It never logs the output or the token.

## Register the runner on the bridge

External MCP servers must be enabled on the bridge first: `TIINY_EXT_MCP=lan` (or `all`); the default `off` keeps them away. The bridge also needs `BRIDGE_AUTH_TOKEN`; without it the bridge refuses to start with external MCP on. See [CONFIGURATION.md](CONFIGURATION.md).

Then, as an admin, from the PC (the bridge at `192.168.1.1:11435` in this example, the runner at `192.168.1.50:9895` as in the config above). `BRIDGE_AUTH_TOKEN` is the bridge's admin token; the `--token-file` after the command name is the runner's token, which is never taken from the command line:

```sh
BRIDGE_AUTH_TOKEN=... tiiny-bridge --cli --url http://192.168.1.1:11435 \
  ext-mcp-add pc http://192.168.1.50:9895/mcp --network lan --timeout 360 \
  --pin cmd_git_status:noapprove,cmd_go_test \
  --token-file ~/.config/tiiny-bridge/runner.token
```

- `--timeout 360` is the bridge's limit for one call, in seconds (5 to 660, default 30). Give it the longest command's `timeout_sec` (300 for `go test` above) plus 60 s for the approval on the runner's terminal.
- `--pin` pins the tools in the same step, with the hash the bridge has just fetched. `cmd_git_status:noapprove` lets an agent's durable job run it without an admin approval; keep `:noapprove` for read-only commands. `cmd_go_test` runs repository code, so it waits for an approved job. `--pin-all` pins every offered tool instead.

The reply lists every offered tool with its definition hash. The pinned tools then show up for admin callers as `ext_pc__cmd_git_status` and `ext_pc__cmd_go_test`. To pin later, use `ext-mcp-pin pc cmd_git_status:<sha256>:noapprove`.

The bridge connects to exactly the registered `IP:port`, without a proxy and without following redirects.

## Risks

- **It runs code on your PC.** That is its purpose. Keep the command list short and specific.
- **`go test` and similar commands run code from the repository**, and agents may have written that code. A "test" command is as powerful as the code in `dir`.
- **Plain HTTP shows the token on the LAN.** Anyone who can watch LAN traffic can read it. Use a trusted wired LAN, keep `allow_from` to the router's IP, and change the token if the LAN is not trusted.
- **What a command does on the network is outside the bridge's egress policy.** The bridge's `egress=local` limits the bridge, not the PC.
- **Keep it off when you do not need it.** Nothing starts the runner automatically.
- **Never run it on the router.** The router build does not contain it, and it refuses to start on OpenWrt.
