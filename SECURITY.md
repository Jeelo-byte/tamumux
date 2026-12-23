# Security Policy

## Supported Versions

Security fixes are released on the latest `v2.x` minor version:

| Version | Supported |
|---|---|
| `2.2.x` (latest) | Yes |
| `< 2.2.0` | Upgrade to latest |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via **GitHub Security Advisories**:
- Open the repository's **Security → Advisories → Report a vulnerability** page on `https://github.com/Jeelo-byte/tamumux/security/advisories/new`.

Please include:
- A clear description of the issue and potential impact
- Affected component (`tamumuxd`, `tamumux`, `tamumux-desktop`, `tamumux-updater`, `opencode-tamumux`, or packaging)
- Minimal reproduction steps or proof of concept (without real API keys or personal data)

We aim to acknowledge reports within 72 hours and coordinate a fix and disclosure timeline with you.

## Security Model & Non-Goals

TamuMux is a strictly local, per-user AI gateway designed around the following boundaries:

- **Loopback-only inference**: Binds strictly to `127.0.0.1:<port>` with constant-time bearer/`x-api-key` auth, strict `Host` validation, restricted browser `Origin` headers, disabled redirects, and an explicit 4-endpoint allowlist (`/v1/models`, `/v1/chat/completions`, `/v1/responses`, `/v1/messages`).
- **User-isolated IPC control plane**: Administrative endpoints are never exposed on TCP/HTTP; they run only over a current-user Named Pipe (Windows SDDL DACL) or `0700`/`0600` non-symlink Unix domain socket with a per-daemon control token.
- **OS credential vault storage**: Upstream keys and the local bearer key are stored in Windows Credential Manager, macOS Keychain, or Linux Secret Service (with an AES-256-GCM local file fallback for headless environments). Secrets, prompts, and model responses are never written to SQLite, logs, diagnostics, or exports.
- **Signed updates**: Official releases pin an Ed25519 public key at build time and verify manifest signature, semver anti-downgrade, platform target, byte size, and SHA-256 checksum before swapping binaries.
- **Single-owner isolation by default (opt-in experimental pooling)**: By default, individual Texas A&M accounts are isolated per owner and vault namespace. Users may explicitly opt into **Experimental Multi-Account Pooling** (`experimental_multi_account_pool`) to route and fail over across multiple accounts/keys simultaneously after acknowledging that pooling keys across multiple TAMU accounts may violate Texas A&M's acceptable-use policies.

> **Disclaimer**: TamuMux is an independent, unofficial open-source project and is not affiliated with, endorsed by, or supported by Texas A&M University or the Texas A&M University System. Users are responsible for complying with Texas A&M's acceptable use policies when using `chat-api.tamu.ai`.
