# WebUI Modern Web Guidance Checklist

Baseline audit of [`webui.html`](webui.html) against `modern-web-guidance@1.0.4` (run via `pnpx modern-web-guidance@latest`), respecting repository constraints:
- **Offline router constraint:** Single embedded HTML file (`//go:embed webui.html`), no CDN, no npm build step, no external fonts.
- **Plain HTTP LAN constraint:** Must work over `http://192.168.1.1:11435` where `navigator.clipboard` and secure-context-only APIs may be unavailable (provide `document.execCommand('copy')` fallback).
- **Binary size constraint:** Embedded in a MIPS OpenWrt binary (`GOMEMLIMIT=14MiB`).

| Guide ID | Requirement | Current State in `webui.html` | Target Proposal Item |
| :--- | :--- | :--- | :--- |
| `sanitize-untrusted-html` | Escape untrusted text (`& < > " '`), prefer `textContent` / DOM nodes over raw HTML string interpolation | **Fixed for B1** (`esc()` + DOM construction + `data-*` delegation in HF search, file list, and `hf.co/` models); remaining sections still use `innerHTML` | **B1** (HF sections), **W3–W4** (remaining lists) |
| `trusted-types` | Enforce Trusted Types / avoid unsafe DOM sinks for CSP compatibility | **Violated** (inline `onclick` handlers and `innerHTML` in older sections; `B1` removes inline `onclick` in HF sections) | **B1**, **N6** (CSP), **W1** |
| `security` | Avoid inline event handlers, add `rel="noopener noreferrer"` on `target="_blank"`, prevent XSS | **Partially fixed** (`B1` adds `rel="noopener noreferrer"` and delegated listeners in HF lists; older sections still have inline `onclick`) | **B1**, **N6** |
| `accessibility` | Accessible button names (`aria-label` when context is needed), keyboard focus styles, semantic landmarks | **Partially fixed** (`B1` adds `aria-label` with model name on Test/Delete/HF buttons; full tab/focus audit pending) | **B1**, **W6** |
| `declarative-dialog-popover-control` | Use native `<dialog>` for modals with `commandfor`/`command="show-modal"` and JS `.showModal()`/`.close()` fallback for older browsers | **Applied in D1** (Support/Donate `<dialog>` uses native `<dialog>` + JS fallback) | **D1**, **W6** |
| `copy-button` | Copy button with accessible name, status feedback, and fallback when `navigator.clipboard` is unavailable over HTTP | **Applied in D1** (Support dialog copy buttons use `navigator.clipboard` with `execCommand('copy')` fallback) | **D1**, **W6** |
| `html` | Semantic `<header>`, `<main>`, `<footer>`, native `<dialog>` / `<details>`, proper button `type="button"` | **Partially applied** (D1 adds footer repo link & native `<dialog>`) | **D1**, **W1** |
| `js` | Prefer `textContent`, `URLSearchParams`, `AbortController`, delegated event listeners instead of inline handlers | **Partially applied** (`B1` uses delegated `click` listeners with `data-*` attributes) | **B1**, **W1–W5** |
| `html` / `js` / `accessibility` / `security` | Use semantic sections and headings, native button controls, accessible names, and text-only DOM construction for static catalogs | **Applied** (`FEATURES` rendering now uses `<section>`/`<h3>`, `button.type`, `aria-label`, and `textContent` instead of catalog `innerHTML`) | Docs consistency / WebUI feature catalog |
| `forms` | Proper `<label for>`, validation after interaction, `autocomplete` attributes | **Violated** in older sections (unlinked `<label>` tags) | **W6** |
| `performance` | Avoid layout thrashing, sequential or prioritized fetches on 400 MHz router | **OK** (`refreshAll()` already sequential; further deferral via tabs) | **W1**, **W5** |
| `dark-mode` / `design-token-reactivity` / `css` | Theme switcher via `[data-theme]` CSS custom properties, `color-scheme: dark`, pre-paint `localStorage` restore, `:focus-visible`, `prefers-reduced-motion` | **Applied in Part I** (`Classic` + `Pastel Night` `#000000` bg / `#f5f5f7` text >19:1, `#0a0a0c` on `#89cff0` >11:1 & `#f8c8dc` >12:1) | **Part I** |
| `responsive-table` / `sortable-table` | Semantic table captions and headers, keyboard-scrollable overflow region, sortable header buttons, and `aria-sort` state | **Applied for M4** (Model Lab leaderboard renders DOM text nodes, keeps one active `aria-sort`, and scrolls within a labelled region) | **M4** |
| `accessibility` / `security` | Hide kiosk-only mutation controls from both visual and accessibility trees while preserving tab navigation and avoiding secret material in URLs | **Applied for X-KIOSK** (`?kiosk=1` hides mutating controls with `display:none`, keeps navigation readable, and omits the kiosk token from URLs) | **X-KIOSK** |
| `tabs` / `scroll-target-on-load` / `ime-safe-enter-submit` / `responsive-table` | Accessible tab semantics and keyboard movement, chat log scrolling, IME-safe submit, and keyboard-scrollable model tables | **Applied for SV5/S5** in `tgcloud-bot/dist/index.html`; Mini App uses text nodes only and native buttons/forms without a CDN or build step | **SV5/S5** |

