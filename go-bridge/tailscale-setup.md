# Tailscale Setup on OpenWrt Router (No Port-Forwarding / CGNAT Friendly)

Tailscale is ideal for a secondary no-DHCP OpenWrt router because it requires **zero port-forwarding** on your main router (works behind double NAT / CGNAT) and provides MagicDNS hostnames for your bridge.

## 1. Install Tailscale on OpenWrt

```sh
opkg update
opkg install tailscale
/etc/init.d/tailscale enable
/etc/init.d/tailscale start
```

*(On routers with limited RAM/flash or without `kmod-tun`, `tailscaled` can run in userspace networking mode.)*

## 2. Join Your Tailnet (+ Optional USB Subnet Routing)

### A) Access `tiiny-bridge` over Tailscale:
```sh
tailscale up --hostname=tiiny-router --accept-dns=false
```
All devices on your tailnet can now reach the bridge at `http://tiiny-router:11435/v1` (or via its `100.x.y.z` Tailscale IP).

### B) Expose the Full Tiiny USB Subnet (`tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`):
Advertise the Tiiny USB subnet (e.g. `192.168.42.0/24`):
```sh
tailscale up --hostname=tiiny-router --advertise-routes=192.168.42.0/24 --accept-dns=false
```
*(Approve the advertised subnet route in your Tailscale admin console.)*

## 3. Optional: Bind Bridge Strictly to Tailscale

In [tiiny-bridge.openwrt](tiiny-bridge.openwrt):
```sh
BRIDGE_TAILSCALE_ONLY="true"
```
At startup, `tiiny-bridge` automatically detects the `tailscale0` IPv4 address (`100.x.y.z`) and binds **only** to that interface. `/health` also reports `"tailscale_ip"`.

## 4. Remote Verification

```bash
curl http://tiiny-router:11435/health
```
Codex `~/.codex/config.toml`:
```toml
base_url = "http://tiiny-router:11435/v1"
```
