# SSRF-REDIRECT — Safe outbound redirect handling

## Goal

Prevent webhook, web fetch, Hugging Face, and other outbound requests from escaping the configured SSRF policy through DNS rebinding or redirects.

## Definition of Done

- DNS answers are validated before any connection is opened.
- The connection is made to the validated IP selected by the resolver.
- Every redirect is revalidated.
- Hugging Face and DuckDuckGo requests remain on their fixed hosts.
- `httptest` coverage proves loopback redirects and mixed public/private DNS answers fail.

## Verification

The full Go test suite and static Go build pass in `golang:1.22-alpine`.
