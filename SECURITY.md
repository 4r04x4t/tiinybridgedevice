# Security Policy

## Reporting a Vulnerability
If you discover a security vulnerability in `tiiny-bridge` or its OpenWrt/script tooling, please report it privately to the repository maintainer via GitHub Security Advisories (`https://github.com/4r04x4t/tiinybridgedevice/security/advisories/new`) rather than opening a public issue.

## Coordinated Disclosure for Device / Third-Party Issues
Weaknesses discovered in the Tiiny Pocket Lab firmware, bundled webapps, or third-party components are reported to the vendor through coordinated disclosure.

## Repository Rules (No Exploit Material)
- **No working credentials, API keys, private keys, or default/bootstrap logins** may be committed to this repository.
- **No step-by-step exploit instructions or ready-to-run RCE/exploit payloads** may be published in docs, tests, or scripts.
- Documented device weaknesses are referenced **by effect and mitigation only** (with CVE IDs where applicable).
- Run `sh scripts/preflight-secrets.sh` before committing, and `sh scripts/preflight-secrets.sh --tree` in CI.

