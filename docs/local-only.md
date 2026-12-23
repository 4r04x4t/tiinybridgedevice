# tiiny-bridge-local (one Linux computer)

`tiiny-bridge-local` is the Linux build and launcher for one computer only. It
runs the bridge on `127.0.0.1:11435`, needs no router and no second computer,
and keeps its settings and state in the user's home. Loopback needs no bridge
token.

## Build

```sh
scripts/build-local.sh              # dist/tiiny-bridge-local for this CPU
scripts/build-local.sh --arch amd64
scripts/build-local.sh --arch all   # dist/tiiny-bridge-local-linux-amd64 and -arm64
```

The build uses the local `go` when it is at least the version in
`go-bridge/go.mod`, else the pinned `golang:1.22-alpine` container.

## Install

```sh
scripts/install-local.sh                        # build and install for this user
scripts/install-local.sh --device-ip 172.27.3.45
scripts/install-local.sh --start                # also enable and start the unit
scripts/install-local.sh --dry-run              # print the steps
```

What it installs:

- `~/.local/libexec/tiiny-bridge-local` — the Linux bridge binary
- `~/.local/bin/tiiny-bridge-local` — the management command
- `~/.config/tiiny-bridge/local.env` (mode 0600) — loopback settings, state
  directory and the Tiiny address
- `~/.config/systemd/user/tiiny-bridge-local.service` — user service

State, with the certificate and key of the HTTPS setting, is kept under
`~/.local/state/tiiny-bridge` through `TIINY_STATE_DIR`, so the bridge does not
need root or `/etc/tiiny-bridge`. If `--device-ip` is given,
the installer sets `TIINY_DEVICE_IP` and `TIINY_OPENAI_UPSTREAM=http://<ip>/v1`.

When the bridge runs as `tiiny-bridge-local`, settings saved from the WebUI,
the CLI or Telegram, and the token or password saved by login "remember", go
to `~/.config/tiiny-bridge/local.env` (mode 0600). The router files
`/etc/init.d/tiiny-bridge` and `/etc/tiiny-bridge/secrets.env` are not used, and
a requested restart runs `systemctl --user restart tiiny-bridge-local.service`.

`local.env` holds one `KEY=value` per line, taken literally. Put a value that
starts with a quote or holds a backslash in double quotes, with a backslash
before each `\`, `"`, `$` and backtick in it; the bridge does the same.

## Use

```sh
tiiny-bridge-local                 # run in the foreground on 127.0.0.1:11435
tiiny-bridge-local start           # start the systemd user service
tiiny-bridge-local status          # service state, WebUI URL and /health
tiiny-bridge-local logs            # follow the service log
tiiny-bridge-local web             # open the local WebUI
tiiny-bridge-local config          # edit local.env
tiiny-bridge-local version
```

Other flags go to the bridge, for example:

```sh
tiiny-bridge-local --mock-model --offline
```

The WebUI is at `http://127.0.0.1:11435/`. On this computer only, OpenAI
clients use `http://127.0.0.1:11435/v1` with any key. Uninstall with
`scripts/install-local.sh --uninstall` (add `--purge` to remove `local.env`).
