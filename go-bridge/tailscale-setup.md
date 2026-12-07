# Tailscale beállítás OpenWrt routerre (CGNAT / Port-Forward nélkül)

A Tailscale ideális a másodlagos, DHCP nélküli OpenWrt routerre, mert **nem igényel port-forwardot** a fő routeren (dupla NAT / CGNAT mögött is azonnal működik), és MagicDNS-sel név szerint elérhetővé teszi a bridge-et.

## 1. Tailscale telepítése OpenWrt-n

```sh
opkg update
opkg install tailscale
/etc/init.d/tailscale enable
/etc/init.d/tailscale start
```

*(Ha kevés a RAM/flash a routeren, vagy nincs `kmod-tun` támogatás, a `tailscaled` userspace módban is futtatható.)*

## 2. Csatlakozás a Tailnethez (+ opcionális USB alhálózat hirdetés)

### A) Csak a `tiiny-bridge` elérése Tailscale-en:
```sh
tailscale up --hostname=tiiny-router --accept-dns=false
```
Ezután minden eszközödről elérhető a bridge: `http://tiiny-router:11435/v1` (vagy a `100.x.y.z` Tailscale IP-n).

### B) Teljes Tiiny USB alhálózat elérése (`tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux` számára is):
Ha meghirdeted a Tiiny USB alhálózatát (pl. `192.168.42.0/24`):
```sh
tailscale up --hostname=tiiny-router --advertise-routes=192.168.42.0/24 --accept-dns=false
```
*(A Tailscale admin felületén engedélyezd a meghirdetett subnet route-ot!)*

## 3. Bridge kötése csak Tailscale-re (opcionális)

A [tiiny-bridge.openwrt](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tiiny-bridge.openwrt) fájlban állítsd be:
```sh
BRIDGE_TAILSCALE_ONLY="true"
```
Induláskor a `tiiny-bridge` automatikusan megkeresi a `tailscale0` interfész `100.x.y.z` IP-címét, és **kizárólag** arra köt rá (a `/health` végpont pedig jelzi a `"tailscale_ip"` mezőt).

## 4. Ellenőrzés távolról
```bash
curl http://tiiny-router:11435/health
```
Codex CLI (`~/.codex/config.toml`):
```toml
base_url = "http://tiiny-router:11435/v1"
```
