---
name: webui-change
description: Rules and checks for changing go-bridge/webui.html, the embedded single-file WebUI of tiiny-bridge. Use before any edit to webui.html or its CSS/JS, a new button or tab, WebUI labels or translations (data-i18n, t(), locales/en.json, hu.json), the kiosk view (?kiosk=1), the Classic / Pastel Night themes, or the Content-Security-Policy and its inline script hashes. Covers modern-web-guidance, data-action delegation, esc(), the X-Tiiny-Client header, size limit, focused tests and a local preview.
---

# Changing the WebUI (go-bridge/webui.html)

The page is one file, embedded with `//go:embed webui.html` in `go-bridge/webui.go`
and served on `GET /` and `GET /ui`. It runs offline on the router, over plain HTTP.
Repo rules: [AGENTS.md](../../../AGENTS.md) sections 3.1 and 4. Code style:
[agile-clean-code](../../../skills/agile-clean-code/SKILL.md). Field notes and test
names: [reference.md](reference.md).

## 1. Before the edit: modern-web-guidance (AGENTS.md 3.1)

One search per UI capability, then retrieve the hits and the discipline guides:

```sh
pnpx modern-web-guidance@latest search "confirm dialog"
pnpx modern-web-guidance@latest retrieve "<id>,<id>"
```

Repo limits win on conflict: one file, no CDN, no npm build step, no external fonts,
small size, plain HTTP on the LAN. Add or update a row in
`go-bridge/webui-guidance.md` and list the guide IDs you applied in your report.

## 2. Hard rules (tests check them)

- **No external resources.** No `<script src=`, `<link rel="stylesheet"`, `@import`,
  `url(http`, no web fonts, no service worker.
- **No inline event handlers.** No `onclick=` in markup or in HTML built by script,
  no `javascript:` URL, no `eval(` / `new Function(` / `setAttribute('on…`.
- **No inline `style="…"` in markup.** Add a class to the `<style>` block. The gauge
  `<i style="width:…">` is the one inline style attribute a script may build.
- **Escape every server value** put into `innerHTML` with `esc()`, or build nodes and
  set `textContent`.
- **Every visible label, heading, summary, button and `dt` text has `data-i18n`.**
- **Both themes keep every colour token.** Classic is `:root { … }`; Pastel Night is
  `[data-theme="pastel-night"] { … }`. `TestWebUIStylesLiveInTheStylesheet` checks a
  fixed list of 13 tokens; a new token goes into both blocks and into that list.
- **Size:** `webui.html` must stay below the cap in `TestWebUIPageDidNotGrow`
  (`go-bridge/webui_round2_test.go`). It is part of the MIPS binary; see
  [mips-router-budget](../mips-router-budget/SKILL.md). Do not raise the cap to fit.

## 3. Adding a button (data-action delegation)

One delegated click listener runs `ACTIONS[el.dataset.action](el)`. Markup and
registry:

```html
<!-- inside an existing <div class="card"> (its .panel-status line shows failures): -->
<button type="button" data-i18n="webui.action.my_thing" data-action="runMyThing">Do my thing</button>
<pre id="myOut"></pre>
<!-- in the page script, next to the other handlers: -->
async function runMyThing() {
  const res = await api('/router/info');
  if (reportPanel('myOut', res)) byId('myOut').textContent = humanText(res.data);
}
```

Then add `runMyThing` to the no-argument list of the registry (above
`// End of the action registry.`). For a fixed text argument use `data-arg="x"` and
the list that calls `fn(el.dataset.arg)`. `TestWebUIActionsAreRegistered` fails for a
`data-action` without a handler. Then add `"webui.action.my_thing": "Do my thing"`
to `go-bridge/locales/en.json` and a Hungarian text to `go-bridge/locales/hu.json`.

**Destructive actions** (delete, unload, restart, radio off) ask first:

1. Add an entry to `const CONFIRM_TEXTS`:
   `myKind: p => [t('webui.confirm.my_title', null, 'Title'), t('webui.confirm.my_text', p, 'Message')],`
2. In the handler call `confirmDestructive('myKind', params, async () => { … api(…) … })`
   before any `api(` call (like `deleteVaultFile`).
3. Add the handler and its gate to the `gated` map, and the kind to the kinds list, in
   `TestWebUIDestructiveActionsAskFirst` (`go-bridge/webui_behaviour_test.go`).
4. Add both `webui.confirm.*` keys to `en.json` and `hu.json`.

`factoryReset` still calls `confirmAction` with hard-coded English: a legacy case,
not the model.

## 4. Translations

- Element text: `data-i18n="webui.…"`; the inline English must equal `en.json`.
- Attributes: `data-i18n-attr="placeholder:webui.k;aria-label:webui.k2"`
  (only `placeholder`, `title`, `aria-label`).
- Script text: `t('webui.key', {name: v}, 'English fallback')`; the fallback must
  equal `en.json`.
- Every used `webui.*` key must be in `en.json` and `hu.json` (with a real Hungarian
  text); an unused `webui.*` key in `en.json` fails too. Placeholders (`{name}`) must
  match between files.
- Values are plain text: no `<` or `>`. Full rules: `docs/TRANSLATING.md`.
- The page loads `GET /i18n` and `GET /i18n/<lang>.json` (`go-bridge/i18n.go`).

## 5. Requests, token and kiosk view

- Every request in the main script goes through `api(path, opts)` or
  `fetch(…, { headers: hdrs(…) })`. `hdrs()` adds `X-Tiiny-Client: webui` and the
  bearer token. No bare `fetch`, no `EventSource` (it cannot send the header). The one
  exception is the language loader (`<script id="i18nLoader">`): it runs before
  `hdrs()` exists and fetches the public `/i18n` routes without headers.
- `?kiosk=1` sets `data-kiosk="true"`. In kiosk mode `api()` refuses anything but
  GET/HEAD, and the page uses only the kiosk token from `sessionStorage`
  (`tiiny_kiosk_token`), never the admin token from `localStorage`.
- Kiosk CSS hides buttons, inputs and `.no-kiosk` elements; mark a control that must
  stay visible with `.kiosk-keep`. The server enforces the same limit
  (`kioskRequestAllowed` in `go-bridge/kiosk.go`).

## 6. Content-Security-Policy: nothing to update by hand

`buildWebUIPolicy(webUIHTML)` in `go-bridge/webui.go` hashes every inline `<script>`
block when the process starts; `applySecurityHeaders` in `go-bridge/p_features.go`
sends it. After changing a script:

1. `go test` re-embeds the page; rebuild the binary only for a browser preview.
2. Run the tests below; `TestWebUIPolicyAllowsOnlyTheHashedInlineScripts` checks
   that each served script block has its hash in `script-src`.
3. Do not add `'unsafe-inline'` or any `src=` script.

## 7. Check it

```sh
sh .claude/skills/webui-change/check.sh
```

It prints the page size against the test cap, runs the WebUI, i18n, locale, CSP and
kiosk tests (local `go`, else the gate's container, as in verify-gate) and lists every failing
test. Then look at the page. Build outside the repo and start the bridge with an
empty environment, so it never reads device addresses, passwords or tokens from
your shell:

```sh
cd go-bridge && CGO_ENABLED=0 go build -ldflags="-s -w" -o /tmp/tiiny-bridge-preview . \
  && env -i PATH="$PATH" HOME="$HOME" /tmp/tiiny-bridge-preview \
     --listen 127.0.0.1:18435 --offline --mock-model
```

Open `http://127.0.0.1:18435/` and `http://127.0.0.1:18435/?kiosk=1` in the desktop
browser pane. Device panels show errors; that is expected. Only look and switch
theme (Settings, Color theme), language and tabs. Do not click write or destructive
actions, and never preview against the real router or device. Stop the process when
done. Before a commit, run the full gate through
[verify-gate](../verify-gate/SKILL.md).
