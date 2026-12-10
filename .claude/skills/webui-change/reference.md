# WebUI reference (webui-change skill)

Load this only when you need a detail. Line numbers drift; find the place with
`rg -n "<marker>" go-bridge/webui.html` and read 50 lines around it.

## Where things live in go-bridge/webui.html

| Marker to search | What it is |
|---|---|
| `document.documentElement.dataset.theme` | First inline script: applies the theme (`localStorage` key `tiiny-theme`, default `classic`) and `data-kiosk` before paint. |
| `[data-theme="pastel-night"] {` | Pastel Night colour tokens. Classic tokens are in the first `:root {` block. |
| `[data-kiosk="true"] button` | Kiosk CSS that hides controls; `.kiosk-keep` and `.no-kiosk` adjust it. |
| `[hidden] { display:none !important; }` | Makes the `hidden` attribute win over component `display` rules. |
| `<script id="i18nLoader">` | Second script: `t()`, `i18nFill()`, `GET /i18n`, language selector (`tiiny-lang` in `localStorage`). |
| `const TOKEN_KEY` | Admin token in `localStorage` (`tiiny_bridge_token`), kiosk token in `sessionStorage` (`tiiny_kiosk_token`). |
| `function hdrs(` | Adds `X-Tiiny-Client: webui` and `Authorization: Bearer …`. |
| `async function api(` | All JSON requests; kiosk GET/HEAD guard; network errors become `{ok:false,status:0,data:{error}}`. |
| `function reportPanel(` | Writes a failure into the card's `.panel-status` line; returns `res.ok`. |
| `function esc(` | HTML escaping of `& < > " '`. |
| `function humanText(` | Turns an API answer into readable text. |
| `function byId(` / `function post(` | Short helpers; a test pins their bodies. |
| `function confirmAction(` | Native `<dialog>` confirmation with a `window.confirm` fallback; takes ready-made title and text. |
| `const CONFIRM_TEXTS` | One entry per destructive kind: `kind: p => [t('webui.confirm.…_title', …), t('webui.confirm.…', p, …)]`. |
| `function confirmDestructive(` | `confirmDestructive(kind, params, fn)`: translated confirmation; `confirmIf(kind, …)` asks only when `kind` is set. |
| `execCommand('copy')` | Copy fallback for plain HTTP, where `navigator.clipboard` may be missing. |
| `const ACTIONS = Object.create(null);` | Action registry; ends at `// End of the action registry.` |
| `ev.target.closest('[data-action]')` | The one delegated click listener. |

Change listeners (`themeSel`, `cfgClient`, `cfgModel`) are attached with
`addEventListener` after the registry. The Support dialog opens declaratively with
`commandfor="supportDlg" command="show-modal"`.

## Server side

| File | What |
|---|---|
| `go-bridge/webui.go` | `//go:embed webui.html`, `webUIContentSecurityPolicy`, `buildWebUIPolicy`, `inlineScriptHashes`, `scriptHashSource` (CR LF and CR become LF before hashing), `handleWebUI` (GET only; HEAD answers 405). |
| `go-bridge/p_features.go` | `applySecurityHeaders`: `nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and the CSP for HTML. |
| `go-bridge/http_dispatch.go` | `/` and `/ui` go to the WebUI; `/i18n` and `/i18n/*` go to `handleI18n`; kiosk write blocks are audited as `kiosk_write_block`. |
| `go-bridge/kiosk.go` | `kioskRequestAllowed` (GET/HEAD only, `/`, `/ui`, `/v1/models` and `kioskReadOnlyPaths`). |
| `go-bridge/i18n.go` | Locale catalog; a locale file is at most 64 KiB (`i18nMaxLocaleBytes`). |
| `go-bridge/main.go` | `--listen` (default `127.0.0.1:11435`), `--offline`, `--lang`, `--kiosk-token` (`BRIDGE_KIOSK_TOKEN`), `--bridge-token` (`BRIDGE_AUTH_TOKEN`). |

The CSP allows `style-src 'self' 'unsafe-inline'`, `img-src 'self' data: blob:`,
`media-src 'self' blob:`, `connect-src 'self'`, `object-src 'none'`,
`base-uri 'none'`, `frame-ancestors 'none'`. A new feature that needs another source
must change `buildWebUIPolicy` and its tests in `webui_csp_test.go`.

## Tests that guard the page

| Test | File | Guards |
|---|---|---|
| `TestWebUIPolicyAllowsOnlyTheHashedInlineScripts` | `webui_csp_test.go` | No unsafe `script-src`; at least 3 inline scripts; each hash present. |
| `TestWebUIHasNoInlineEventHandlers` | `webui_csp_test.go` | No `on*=` attributes, `javascript:`, `eval(`, `new Function(`. |
| `TestWebUIActionsAreRegistered` | `webui_csp_test.go` | Every `data-action` has a handler; at least 110 controls. |
| `TestWebUIKeysExistAndMatchInlineEnglish` | `webui_i18n_test.go` | Keys exist in `en.json`, inline English equals it, no unused `webui.*` key. |
| `TestWebUIStaticShellIsTranslatable` | `webui_i18n_test.go` | Tabs carry keys; no bare `<h2>`. |
| `TestWebUIStaticTextsAreTranslated` | `webui_round2_test.go` | Labels, headings, buttons have `data-i18n`; every `webui.*` key in `hu.json`, long texts not left in English. |
| `TestWebUIScriptFallbacksMatchEnglish` | `webui_behaviour_test.go` | `t()` fallbacks equal `en.json`. |
| `TestEmbeddedLocaleFilesFollowTheRules` | `i18n_test.go` | Key format, no `<>`, no empty value, no duplicates, placeholders match English, size limit. |
| `TestWebUIStylesLiveInTheStylesheet` | `webui_round2_test.go` | No inline `style=` in markup; scripts build only the gauge `style="`; spacing and focus rules; both themes define the 13 listed colour tokens. |
| `TestWebUIPageDidNotGrow` | `webui_round2_test.go` | Size cap; no external resource; no service worker. |
| `TestWebUIEscapesServerDataBeforeParsingItAsHTML` | `webui_security_test.go` | Server values go through `esc()`. |
| `TestWebUIRequestsCarryTheToken` | `webui_security_test.go` | No `EventSource`; downloads use `data-auth-download`. |
| `TestWebUINamesItselfAsAClient` | `webui_round2_test.go` | `hdrs()` sends `X-Tiiny-Client: webui`; every `fetch` after `const themeSel` uses `hdrs(` (the i18n loader is before it). |
| `TestWebUIKioskViewNeverUsesTheAdminToken` | `webui_behaviour_test.go` | Kiosk token storage and visible kiosk token field. |
| `TestWebUIDestructiveActionsAskFirst` | `webui_behaviour_test.go` | Handlers in the `gated` map call `confirmDestructive` before `api(`; each kind has `t('webui.confirm.` texts. |
| `TestWebUIControlsHaveAccessibleNames` | `webui_behaviour_test.go` | Every control has an accessible name. |

`go test -list 'WebUI' .` in `go-bridge/` lists the rest (routing panel, kiosk
layout, tabs, button hierarchy, copy buttons, refresh behaviour).

## Local run notes

- Run the preview with `env -i` (see SKILL.md section 7). Without it the bridge
  takes `TIINY_DEVICE_IP`, `TIINY_PASSWORD`, `TIINY_PINNED_MODEL`,
  `BRIDGE_AUTH_TOKEN`, cloud API keys and more from your shell, and logs in to a
  real device at boot. `--offline` does not stop that.
- The bridge starts without a Tiiny device. As a normal user it logs that
  `/etc/tiiny-bridge` cannot be created and keeps routes in memory; that is fine.
- `GET /i18n` answers `{"default":"en","languages":["en","hu"]}`.
- To try the kiosk view with a token, make a throwaway one for this run only and
  type it into the Bridge token field of `?kiosk=1` and press Save Token (the
  `kioskPrompt` banner asks for it); never write a token into a repo file:

  ```sh
  k=$(head -c12 /dev/urandom | od -An -tx1 | tr -d ' \n')
  env -i PATH="$PATH" HOME="$HOME" /tmp/tiiny-bridge-preview \
    --listen 127.0.0.1:18435 --offline --mock-model --kiosk-token "$k"
  ```
