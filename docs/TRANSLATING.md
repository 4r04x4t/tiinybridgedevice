# Translating tiiny-bridge

The bridge keeps its user interface texts in a message catalog: one flat JSON file per language in [`go-bridge/locales/`](../go-bridge/locales/). The files are embedded into the binary at build time, so a router needs nothing besides the binary and stays fully offline.

Adding a language means adding one file. No Go, HTML or JavaScript change is needed.

## Add a language

1. Copy `go-bridge/locales/en.json` to `go-bridge/locales/<lang>.json`, where `<lang>` is the lower-case two- or three-letter language code (`hu`, `de`, `pt`, `fil`). Do not add a region: use `pt.json`, not `pt-BR.json`.
2. Translate the **values**. Leave every key exactly as it is.
3. Keep every `{placeholder}` that the English text contains. You may move placeholders around so that the sentence reads naturally.
4. Delete the entries you do not want to translate yet. A missing key is not an error; the English text is shown instead.
5. Run the full gate from the repository root:
   ```sh
   sh scripts/verify.sh 2>&1 | tail -n 8
   ```
   It must end with `VERIFY OK`. The gate rejects a locale file that breaks one of the rules below and names the file and the key.
6. Rebuild and restart the bridge. The new language appears in `GET /i18n` and can be selected with `--lang <lang>`.

## File format

```json
{
  "telegram.model_ready": "Model ready: {model}",
  "telegram.no_models": "No models available."
}
```

- One JSON object, UTF-8, string values only. No nesting, no arrays, no comments.
- `en.json` is the base and the single source of truth for which keys exist. A key that is not in `en.json` is rejected.
- A locale file may be at most 64 KiB.

## Key naming rules

- Lower-case dotted names: `area.name` or `area.group.name`, using `a-z`, `0-9` and `_` (first segment: letters and digits only).
- The first segment is the area that shows the text: `telegram.` for bot replies, `webui.` for the embedded console, `web.` for the router-side web tools.
- A key names the meaning of the text, not its wording (`telegram.device_unreachable`, not `telegram.tiiny_usb_nem_elerheto`).
- Keys are never renamed for a wording change. A new meaning gets a new key in `en.json` first.

## Placeholder rules

- Placeholders are named and written in braces: `{model}`, `{error}`, `{count}`.
- The bridge fills them with a plain text replacement. There are no `%s` / `%d` format verbs in translatable text, so a translation cannot break formatting.
- A translation must use exactly the same set of placeholders as the English text of that key. Order and repetition are free.
- The inserted value is never translated and never interpreted again: a model name or an error message that happens to contain braces is shown as it is.

## Text rules

- Values are rendered as plain text, never as HTML. The characters `<` and `>` are not allowed in any value. Command syntax such as `/load <id>` is added by the bridge and is not part of the catalog.
- Do not translate command names (`/status`), flag names (`--device-ip`), product names or model identifiers.
- A line break is written as `\n`.

## What is translated and what is not

Translated (lives in the catalog):

- Fixed texts of the user interface: labels, headings, buttons, confirmations, hints and the bot's own error replies.

Not translated (stays in English, outside the catalog):

- API error messages. Every HTTP error keeps the OpenAI shape `{"error":{"message","type","code"}}` with an English `message`, because client programs read them.
- Log lines and the audit trail.
- Model output, and anything the Tiiny device or another upstream returns. The bridge passes it through unchanged.
- Command names, flag names, JSON field names and diagnostic `key=value` lines.

## How the language is chosen

- **Bridge default.** `--lang <lang>` or the `TIINY_LANG` environment variable, default `en`. Region and case are ignored (`hu-HU`, `HU` and `hu_HU` all mean `hu`). An unknown value falls back to `en` and writes one log line. See [CONFIGURATION.md](CONFIGURATION.md).
- **WebUI.** In this order: the language picked in the header selector (kept in the browser's `localStorage` under `tiiny-lang`), else the first browser language that has a locale file, else the bridge default. The selector lists the languages from `GET /i18n` and applies a change at once, without a reload. If the catalog cannot be loaded, the page stays in English.
- **Telegram bot.** Each reply uses the `language_code` that Telegram sends with the sender of the message or button press. If that language has no locale file, or Telegram sends none, the bridge default is used. Texts that are not addressed to one sender use the bridge default: the pinned status dashboard, the command list shown in the Telegram menu, and replies to jobs started over HTTP.
- **HTTP clients.** `POST /router/telegram/command` answers in the best match of the request's `Accept-Language` header, else in the bridge default.
- **Router-side web tools.** The "no results" text of `web_search` uses the bridge default, except when the search was started by a Telegram user.
- **Fallback order for every single text.** The selected language, then English, then the key itself. A half-finished translation is therefore always usable.

## Marking WebUI text as translatable

For developers changing [`go-bridge/webui.html`](../go-bridge/webui.html):

- Element text: `<h2 data-i18n="webui.heading.token_usage">Token Usage (/stats)</h2>`. The element must contain text only, because the loader replaces its whole content with `textContent`.
- Attributes: `data-i18n-attr="placeholder:webui.some.key;aria-label:webui.other.key"`. Only `placeholder`, `title` and `aria-label` are accepted.
- Strings built in JavaScript: `t('webui.some.key', {count: 3}, 'English fallback')`.
- Keep the English text inline. It is what the page shows before the catalog arrives and when it cannot be loaded, and a test requires it to be identical to the value in `en.json`.
- Do not put `data-i18n` on an element whose text the script changes later; use `t()` at the place that changes it.
- Right-to-left languages (`ar`, `he`, `fa`, `ur`) get `<html dir="rtl">`. Use logical CSS properties (`margin-inline-start`, `text-align:start`) in new styles.

## HTTP interface

Both routes are public (no token), like `/manifest.json`; the catalog contains no secrets.

| Route | Result |
|---|---|
| `GET /i18n` | `{"default":"en","languages":["en","hu"]}`: the bridge default and every language that has a locale file, English first. |
| `GET /i18n/<lang>.json` | The complete catalog for that language: the English base overlaid with the translation, so every key is present. Sent with a short `Cache-Control`. |

An unknown or malformed language returns `404` and any method other than `GET` returns `405`, both in the OpenAI error shape.

## Memory use on the router

English is parsed once and kept. Every other language is parsed the first time it is needed, and at most four are kept in memory; the least recently used one is dropped when a fifth is requested.
