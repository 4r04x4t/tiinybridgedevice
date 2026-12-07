# Tiiny Local Bridge — Technikai Specifikáció

## 1. Cél és áttekintés
A **Tiiny Local Bridge (`tiiny-bridge`)** egy könnyűsúlyú, külső függőségektől mentes **Go** alapú lokális adapter és hálózati gateway, amely egységesíti a Tiiny AI Pocket Lab végpontok és a külső kliensek (OpenAI Codex CLI, DeepSeek/OpenAI/Anthropic/Ollama harnesszek, `tiiny-remote`, `tiiny-control-panel`, `tiinyos-linux`, valamint Telegram) közötti kommunikációt.

A célhardver egy **lecsupaszított OpenWrt router**, amely:
- **USB-kábellel és/vagy Wi-Fi-vel** kapcsolódik a Tiiny eszközhöz,
- **DHCP-szerver nélkül** csatlakozik egy meglévő fő router LAN-jára (dumb AP / USB-to-LAN appliance módban),
- opcionálisan **WireGuard split-tunnel** és beépített **Telegram Bot** segítségével bárhonnan, távolról is kezelhetővé teszi a Tiiny-t,
- **Model Pinning Watchdog** segítségével folyamatosan figyeli és szükség esetén kényszerített újraindítással (`unload_all` → `start`) fixen tartja a kiválasztott modellt.

---

## 2. Azonosított Tiiny protokoll- és kompatibilitási problémák (`dev.tiiny.ai`)

| Terület | Tapasztalt / dokumentált eltérés | Bridge megoldás |
|---|---|---|
| **Codex TUI `model/list`** | `modelProviderNotConfigured` (`-32600`), `codex exec` fallback figyelmeztetéssel | Explicit `[model_providers.tiiny_bridge]` konfig + normalizált `/v1/models` |
| **`/v1/responses`** | A `dev.tiiny.ai` nem dokumentálja a Responses API-t (csak `/v1/chat/completions`-t) | `translate` mód: `/v1/responses` ↔ `/v1/chat/completions` + SSE eseményfordítás |
| **`/v1/models` séma** | A Tiiny SDK doksi szerint sem kompatibilis a szabvány sémával | Szigorú OpenAI `{"object":"list","data":[...]}` normalizálás |
| **Gateway hibák (`401`)** | Lapos JSON (`{"error":"unauthorized","reason":...}`) nested objektum helyett | Egységes OpenAI `{"error":{"message","type","code"}}` hibaformátum |
| **Virtuális `Host:` routing** | Ugyanazon IP-n eltérő `Host:` fejlécek (`openai.api.tiiny`, `auth.api.tiiny.local`, `wifi.api.tiiny`, `kb.tiiny.local`, `connector.api.tiiny`) | `--device-ip` / `--wifi-ip` mellett automatikus `Host:` injektálás `/etc/hosts` nélkül |
| **240s NPU timeout** | Hosszú inferencia / SSE stream megszakadhat kliens/proxy timeout miatt | Nincs globális `Client.Timeout`; `ResponseHeaderTimeout: 240s` + soronkénti `Flusher` |

---

## 3. Rendszerarchitektúra és szállítási rétegek

### 3.1. Kettős kapcsolat a Tiiny felé (USB + Wi-Fi failover)
- **Elsődleges link (`--device-ip` / `TIINY_DEVICE_IP`)**: USB-C hálózati interfész (`usb0`, RNDIS / CDC-ECM). *(Megjegyzés: az USB kapcsolat csak lokális hálózati elérést ad a Tiiny és a router között; a Tiiny saját eszközszintű interneteléréséhez — pl. modell-letöltés, Connectors, firmware-frissítés — a `dev.tiiny.ai` szerint is a Tiiny Wi-Fi kapcsolata szükséges.)*
- **Másodlagos / alternatív link (`--wifi-ip` / `TIINY_WIFI_IP`)**: Wi-Fi kapcsolat (ha a router Wi-Fi STA-ként vagy közös LAN-on keresztül éri el a Tiiny-t).
- **Automatikus figyelés és átváltás**: a bridge periodikusan ellenőrzi mindkét végpont elérhetőségét (`/v1/models` próba, 2s timeout). Ha az USB elérhető, az az aktív (`active_transport: "usb"`); ha megszakad, automatikusan átvált a Wi-Fi linkre (`"wifi"`).
- **Webes böngészés USB-only módban is**: mivel a `--web-tools` (`web_search` / `web_fetch`) és a Telegram Bot a **router saját vezetékes internetkapcsolatát** használja, a Tiiny-n futó modell akkor is tud élőben keresni a neten, ha a Tiiny kizárólag USB-n csatlakozik és nincs rajta aktív Wi-Fi.

### 3.2. Útvonalak (egyetlen porton: `:11435`)
| Útvonal | Cél (Host fejléc) | Funkció |
|---|---|---|
| `/v1/*` | `openai.api.tiiny` | OpenAI inferencia (`/v1/models`, `/v1/chat/completions`, `/v1/responses` adapter, `/v1/embeddings`, `/v1/files`, stb.) |
| `/anthropic/*` | `anthropic.api.tiiny` | Anthropic Messages API (`/v1/messages`) |
| `/ollama/*` | `ollama.api.tiiny` | Ollama API (`/api/chat`) |
| `/api/v1/*` | közvetlen eszköz-IP | Modellek (`download`, `start`, `stop`, `unload_all`), NPU státusz, feladatok, rendszer (`reboot`, `shutdown`) |
| `/manage/auth/*` | `auth.api.tiiny.local` | Eszközaktiválás, fiók és jelszókezelés |
| `/manage/wifi/*` | `wifi.api.tiiny` | Tiiny Wi-Fi ki/be, szkennelés, csatlakozás |
| `/manage/vault/*` | `kb.tiiny.local` | Vault fájlok, indexelés, szemantikus keresés, Profil (`/kb/user-context`) |
| `/manage/connector/*` | `connector.api.tiiny` | Külső connectorok és MCP beállítások |
| `/device.json` | `<active-ip>:39218` | Eszköz discovery metaadat |
| `/health` | belső + próba | Aktív transport (`usb`/`wifi`), elérhetőség és Watchdog állapot |

---

## 4. Model Pinning Watchdog (`--pinned-model`)
A bridge folyamatosan figyeli, hogy a kiválasztott modell betöltve maradjon a Tiiny-n:
1. `--pin-interval` (alapértelmezés: `20s`) időközönként lekéri a `/api/v1/models/running` végpontot.
2. Ellenőrzi, hogy a `--pinned-model` (pl. `Qwen/Qwen3-Coder-Next`) szerepel-e a futó modellek között.
3. Ha a modell leállt vagy kiürült:
   - Azonnal meghívja a `POST /api/v1/models/<model_id>/start` végpontot.
   - Ha a `start` sikertelen (pl. betelt NPU memória más modell miatt) és `--pin-force-reload=true` aktív, végrehajt egy kényszerített oda-vissza kapcsolást: `POST /api/v1/models/unload_all` → `2s` várakozás → `POST /api/v1/models/<model_id>/start`.
4. A visszatöltések számát (`recoveries`), utolsó ellenőrzést és hibákat a `/health` JSON `watchdog` objektuma publikálja.

---

## 5. Lecsupaszított OpenWrt router profil (DHCP nélkül)

### 5.1. Alapelv
A másodlagos router kizárólag **USB/Wi-Fi ↔ LAN/WireGuard bridge** szerepet tölt be:
- **Kikapcsolt szolgáltatások**: `dnsmasq` (DHCP/DNS szerver), `odhcpd`, opcionálisan a `uhttpd`/LuCI webes felület is elhagyható a flash/RAM spórolásához.
- **Szükséges minimális csomagok**:
  - `kmod-usb-net-rndis` / `kmod-usb-net-cdc-ether` (Tiiny USB-hálózathoz)
  - `wpad-basic-mbedtls` (ha Wi-Fi kliens/STA kapcsolatra is használjuk a routert)
  - `ca-bundle` (a Telegram Bot `https://api.telegram.org` TLS ellenőrzéséhez)
  - `wireguard-tools`, `kmod-wireguard` (opcionális VPN távoli eléréshez)
- **Hálózat**:
  - `lan`: fix IP a fő router alhálózatán (pl. `192.168.1.250/24`), `gateway` és `dns` a fő routerre (`192.168.1.1`) mutat.
  - `tiinyusb` (`usb0`): `proto 'dhcp'`, **`option defaultroute '0'`** (hogy a router kimenő internetforgalma ne az USB kábel felé menjen).

---

## 6. Távoli elérés és biztonság
1. **LAN / WireGuard / Tailscale (`--bridge-token` + opcionális TLS)**:
   - A `--bridge-token` (`BRIDGE_AUTH_TOKEN`) külön hitelesíti a távoli klienseket, miközben a `--tiiny-key` (`TIINY_API_KEY`) csak helyben injektálódik a Tiiny felé.
   - **WireGuard split-tunnel** (`10.66.66.0/24`) vagy **Tailscale** (`--tailscale-only` automatikus `tailscale0` kötés + `--advertise-routes` az USB alhálózat felé, port-forward nélkül).
   - Közösségi kliensek támogatása:
     - `codex` CLI / DeepSeek-kompatibilis harnesszek → `http://<router-vagy-vpn-ip>:11435/v1`
     - `tiiny-remote` (Android), `tiiny-control-panel` (Web), `tiinyos-linux` (Desktop) → WireGuard `wg0` ↔ `usb0` L3 forwardinggal vagy Tailscale subnet route-on át.
2. **Beépített Telegram Bot (`--tg-token`, `--tg-allowed-users`)**:
   - Kimenő HTTPS `long polling` (port-forward és publikus IP nélkül is működik dupla NAT mögül).
   - Szigorú numerikus user ID whitelist (`--tg-allowed-users`).
   - Parancsok: `/status`, `/models`, `/load <id>`, `/unload <id>`, `/interrupt`, `/web <kérdés>`, `/ask <szöveg>`, `/help`.
3. **Élő internetelérés a modellnek (`--web-tools` + `/web` + router NAT)**:
   - **Routeres Web Tool Loop (`--web-tools` / `TIINY_WEB_TOOLS=true`)**: ha a kliens nem küld saját `tools`-t és a kérés non-streaming `/v1/chat/completions`, a bridge automatikusan injektálja a `web_search` (DuckDuckGo Lite) és `web_fetch` (HTTP GET + HTML tisztítás) toolokat, lefuttatja a keresést/letöltést a router internetkapcsolatán, majd visszaadja a Tiiny modellnek a végső válaszhoz (max. 4 kör).
   - **Telegram `/web <kérdés>`**: közvetlen internetes keresés + Tiiny összefoglaló (akkor is működik, ha az adott modell nem támogatja a JSON tool callingot).
   - **Tiiny eszköz saját netelérése**: Wi-Fi kapcsolaton vagy a router `usb0` → `lan` NAT/forwarding szabályán keresztül.

---

## 7. Munkakönyvtár fájljai
- [bridge.py](file:///home/ot4/Documents/tiinylocalbridge/bridge.py) — Python 3 prototípus (referencia / gyors helyi teszt)
- [codex-config.example.toml](file:///home/ot4/Documents/tiinylocalbridge/codex-config.example.toml) — Codex CLI konfiguráció
- [test_bridge.sh](file:///home/ot4/Documents/tiinylocalbridge/test_bridge.sh) — `curl` füstteszt szkript
- [go-bridge/main.go](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/main.go) — Go HTTP/SSE bridge és vezérlősík router
- [go-bridge/watchdog.go](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/watchdog.go) — USB/Wi-Fi failover és Model Pinning Watchdog
- [go-bridge/telegram.go](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/telegram.go) — Beépített Telegram Bot
- [go-bridge/tiiny-bridge.service](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tiiny-bridge.service) — `systemd` unit általános Linux hostra
- [go-bridge/tiiny-bridge.openwrt](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tiiny-bridge.openwrt) — OpenWrt `procd` init szkript
- [go-bridge/wireguard-setup.md](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/wireguard-setup.md) — OpenWrt WireGuard split-tunnel útmutató
- [go-bridge/tailscale-setup.md](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/tailscale-setup.md) — OpenWrt Tailscale (port-forward nélküli) útmutató
- [go-bridge/dumb-ap-router-setup.md](file:///home/ot4/Documents/tiinylocalbridge/go-bridge/dumb-ap-router-setup.md) — DHCP nélküli másodlagos router útmutató

