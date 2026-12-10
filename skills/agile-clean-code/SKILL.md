---
name: agile-clean-code
description: Mandatory Agile Clean Code and anti-spaghetti engineering standards for all coding LLMs working in this repository. Use before writing or refactoring any Go or shell code. Never use Python (AGENTS.md invariant 11).
---

# Agile Clean Code & Anti-Spaghetti Standards

Every coding LLM working in this repository MUST write clean, modular, readable code. Spaghetti code, monolithic functions, and copy-paste duplication are strictly forbidden.

## 1. Core Clean Code Rules (DO / DON'T)

### Keep Functions Small & Single-Purpose
- **DO:** Aim for functions under ~30–50 lines that do one clear job. Extract cohesive helpers (`parseRetryAfter`, `applyTokenGuardrails`, `detectTailscaleIP`).
- **DON'T:** Cram routing, JSON parsing, retry loops, and response formatting into a single 200-line handler.

### Shallow Nesting & Early Returns
- **DO:** Use guard clauses (`if err != nil { return ... }`) at the top of functions so the happy path stays at shallow indentation (<= 3 levels).
- **DON'T:** Nest `if / else / for / switch` 5+ levels deep.

### Zero Duplication (DRY) & Table-Driven Variants
- **DO:** Extract shared helpers (`callDevice`, `writeJSON`, `normalizeErrorBytes`) and use maps/tables or `switch` blocks for protocol/host variants.
- **DON'T:** Copy-paste HTTP client setup, auth header injection, or error JSON formatting across multiple handlers.

### Meaningful Names & Intent-Revealing Comments
- **DO:** Use explicit names (`isLargeUpload`, `activeDeviceURL`, `maxContextChars`) and short comments explaining **why** a non-obvious constraint exists (e.g., why `Client.Timeout` is omitted for SSE).
- **DON'T:** Use cryptic 1-letter variable names outside tiny loop indices, or write comments that merely restate the syntax.

### Agile Incremental Changes
- **DO:** Deliver small, working, verifiable slices (edit one cohesive concern, run `go build` / `bash -n`, update `CHANGELOG.md` for a user-facing change).
- **DON'T:** Mix unrelated refactors, formatting churn, and feature work into one giant unverified diff.

---

## 2. Pre-Commit Cleanliness Check
Before finishing any code change, verify:
1. No duplicated blocks were introduced.
2. Every new function has a single responsibility and shallow nesting.
3. Error paths return early and normalize errors cleanly.
4. Build and smoke checks pass (`go build` via `podman` or `go`, `bash -n`; no Python).

