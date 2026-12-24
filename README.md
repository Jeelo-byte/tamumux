<div align="center">

<img src="assets/icon.png" width="96" height="96" alt="TamuMux logo">

# TamuMux

**Cross-platform local AI gateway, desktop app, interactive TUI, and CLI for Texas A&M University (`chat-api.tamu.ai`) with OpenAI- and Anthropic-compatible loopback endpoints.**

[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Desktop](https://img.shields.io/badge/Desktop-Wails%20v2%20%2B%20React-db2777)](desktop/)
[![Platforms](https://img.shields.io/badge/Platforms-Windows%20x64%20%7C%20macOS%20arm64%20%7C%20Linux%20x64-111827)](packaging/)
[![Security](https://img.shields.io/badge/Loopback%20Only-127.0.0.1-16a34a)](SECURITY.md)
[![License: MIT](https://img.shields.io/badge/License-MIT-500000)](LICENSE)
[![Release](https://img.shields.io/github/v/release/Jeelo-byte/tamumux?label=Download&color=500000)](https://github.com/Jeelo-byte/tamumux/releases/latest)

</div>

---

## Install

### Windows (x64)

**WinGet** *(uses the release's WinGet 1.6 manifests; run `winget settings --enable LocalManifestFiles` once in an elevated terminal until `Jeelo-byte.TamuMux` is published to `microsoft/winget-pkgs`)*:

```powershell
$d="$env:TEMP\tamumux-wg"; mkdir $d -Force | Out-Null; curl.exe -fsSLo "$d.tgz" https://github.com/Jeelo-byte/tamumux/releases/download/v2.2.3/winget-manifests-2.2.3.tar.gz; tar -xzf "$d.tgz" -C $d; winget install --manifest $d
```

**PowerShell** *(direct per-user installer, no admin required)*:

```powershell
$f="$env:TEMP\TamuMux-Setup.exe"; curl.exe -fsSLo $f https://github.com/Jeelo-byte/tamumux/releases/download/v2.2.3/TamuMux-Setup-2.2.3-windows-amd64.exe; & $f /SILENT /NORESTART
```

### macOS (Apple Silicon / arm64)

**Homebrew**:

```bash
brew tap jeelo-byte/tamumux https://github.com/Jeelo-byte/tamumux.git && brew install --cask jeelo-byte/tamumux/tamumux
```

Because macOS builds are ad-hoc signed (not Apple-notarized), clear the quarantine attribute once before first launch:

```bash
xattr -dr com.apple.quarantine /Applications/TamuMux.app
```

### Linux (x64)

**Debian / Ubuntu (`.deb` via `apt`)**:

```bash
curl -fsSLo /tmp/tamumux.deb https://github.com/Jeelo-byte/tamumux/releases/download/v2.2.3/tamumux_2.2.3_amd64.deb && sudo apt install -y /tmp/tamumux.deb
```

**AppImage** *(any x64 distro)*:

```bash
curl -fsSLO https://github.com/Jeelo-byte/tamumux/releases/download/v2.2.3/TamuMux-2.2.3-linux-amd64.AppImage && chmod +x TamuMux-2.2.3-linux-amd64.AppImage && ./TamuMux-2.2.3-linux-amd64.AppImage
```

> Direct installers, portable ZIPs, headless CLI tarballs, `SHA256SUMS.txt`, and Ed25519-signed manifests are on **[GitHub Releases](https://github.com/Jeelo-byte/tamumux/releases/latest)**.

---

## Why TamuMux?

Point your IDE or CLI (**OpenCode, Claude Code, Codex CLI, Zed, Aider, Roo Code, Continue, Cline**, or any local OpenAI/Anthropic-compatible client) at **one stable local URL** (`http://127.0.0.1:4000/v1` for OpenAI, `http://127.0.0.1:4000` for Anthropic `/v1/messages`) and **one persistent local key**. TamuMux runs a single shared per-user background gateway (`tamumuxd`) strictly scoped to Texas A&M (`chat-api.tamu.ai`) that:

- **Keeps secrets strictly in your OS vault** — Windows Credential Manager, macOS Keychain, or Linux Secret Service (with an AES-256-GCM encrypted fallback for headless servers). Upstream keys, prompts, and model outputs never touch SQLite, logs, diagnostics, exports, or IDE config files.
- **Gives full GUI, TUI, and CLI parity** — Manage accounts, keys, routing rules, daily budgets, IDE connections, activity logs, and signed updates from the redesigned native desktop window (`tamumux-desktop`), the 80×24 keyboard TUI (`tamumux`), or scriptable `--json` CLI commands. Every interface shares live state over authenticated user-only IPC (Windows Named Pipes / Unix domain sockets + SSE).
- **Unified Dashboard, macOS Menu Bar & Atoll Dynamic Island** — Track live token counts (`input / output / total`), overall spend, Commercial Cloud (`$20/day`) and TAMUS Hosted (`$100/day`) budgets, and account-by-account usage/reset breakdowns in the GUI dashboard, TUI dashboard, native macOS menu bar item, and optional **Atoll** Dynamic Island Live Activity (`ws://127.0.0.1:9020`).
- **Speaks both OpenAI and Anthropic locally** — Supports `/v1/models`, `/v1/chat/completions`, `/v1/responses`, and native Anthropic `/v1/messages` (with `x-api-key` or Bearer auth, streaming SSE, and tool calls) so Claude Code and OpenAI tools share the exact same TAMU ledger, failover, and budget controls.
- **Survives closing any UI** — Closing the desktop app or TUI leaves `tamumuxd` serving your IDE cleanly in the background.

---

## Architecture

```mermaid
flowchart LR
    IDE["IDEs & Local CLIs<br/>(OpenCode, Claude Code, Codex, Zed, Aider, Continue, Cline)"] -->|"http://127.0.0.1:4000/v1 (OpenAI)<br/>http://127.0.0.1:4000/v1/messages (Anthropic)<br/>Local Bearer / x-api-key"| INF["Loopback Inference Listener"]
    GUI["Desktop GUI (Wails v2)"] -->|"User-Only IPC + SSE"| CTRL["Authenticated Control Plane<br/>(Named Pipe / Unix Socket)"]
    TUI["Interactive TUI (Bubble Tea)"] -->|"User-Only IPC + SSE"| CTRL
    CLI["Scriptable CLI (--json)"] -->|"User-Only IPC"| CTRL

    subgraph DAEMON["tamumuxd (Single-Instance Per-User Service)"]
        CTRL
        INF
        ROUTER["Dynamic Router &<br/>Fairness Engine"]
        LEDGER["SQLite WAL Ledger &<br/>DST Budget Tracker"]
        VAULT["OS Credential Vault"]
        INF --> ROUTER
        ROUTER --> LEDGER
        ROUTER --> VAULT
        CTRL --> LEDGER
        CTRL --> VAULT
    end

    INF -->|"HTTPS + Selected Upstream Key<br/>/openai/models, /chat/completions, /responses"| TAMU["https://chat-api.tamu.ai"]
```

---

## Feature Parity Across Desktop GUI, TUI, and CLI

| Area | Desktop GUI (`tamumux-desktop`) | Interactive TUI (`tamumux`) | Scriptable CLI (`tamumux <cmd> --json`) |
|---|---|---|---|
| **Unified Dashboard** | Live token counter, overall spend, OpenAI + Anthropic URLs, confirmed local key copy, Commercial ($20) & TAMUS Hosted ($100) budget gauges, **account-by-account usage & reset cards**, live route feed, macOS menu bar & Atoll Live Activity | 80×24 monochrome-safe live dashboard with live token totals, ASCII budget bars, account-by-account breakdown & detail modal | `tamumux start`, `stop`, `status`, `doctor`, `keys local-copy` |
| **Accounts & Keys** | Group by owner/bucket, quick API key setup, add/rename/test/replace/enable/pause/reorder/remove, masked secret input (never reveals saved secrets), local-removal vs upstream-revocation confirmation | Full keyboard CRUD (`a`, `n`, `t`, `x`, `e`, `p`, `d`), masked secret entry, confirmations | `tamumux accounts ...`, `tamumux keys add --key-stdin`, `test`, `replace`, `remove` |
| **Routing & Limits** | Usage-aware / priority / weighted round-robin strategies, weights, concurrency caps, opt-in hard caps, allowlists, fallback consent, interactive **Dry-Run Route Simulator** | Policy editor, model list, route simulation | `tamumux routes show/set/simulate`, `tamumux limits show/set/snapshot`, `tamumux models list/refresh/price-set` |
| **Usage & Analytics** | Today / Month / 30d / Custom date breakdowns + **SVG daily trend & share charts**, manual balance reconciliation, sanitized CSV/JSON export | Usage summaries + manual snapshot entry (`b`) | `tamumux usage show/reconcile/export` |
| **IDE & CLI Connections** | One-click setup & diff preview for **OpenCode (+ plugin), Claude Code, Codex CLI, Zed, Aider, Continue**; setup & verify for **Cline, Roo Code/Kilo Code, Generic**; Cursor localhost notice | Integration status, one-click install (`i`), preview (`p`), verify (`v`), disconnect (`d`) | `tamumux opencode install/status/remove/demo`, `tamumux connect/disconnect <client>` |
| **Activity & Settings** | Live redacted decision stream, search, retention, login startup toggle, macOS Menu Bar & Atoll Dynamic Island toggles, Doctor diagnostics, Ed25519 signed updates & rollback | Live redacted event log (`/` search), update check/apply/rollback | `tamumux events list/follow`, `tamumux update check/apply/rollback` |

---

## Updating TamuMux

Choose **Service > Check for Updates** in the desktop app, press **U** when the terminal dashboard offers an update, or run `tamumux update apply`. Automatic checks announce a release. Installation starts after you confirm.

One update covers the running service's installation, including its CLI/TUI, updater, bundled desktop app and OpenCode plugin. The service waits for active requests, then restarts. A desktop window that started the update reopens automatically. Reopen other sessions to load the new code. A separate CLI-only installation has its own update path.

If the operating system requires help, TamuMux tries to reveal the verified download in your file manager. See [update recovery](docs/TROUBLESHOOTING.md#7-failed-updates--rollback) for platform-specific steps.

## Quick Start

### 1. Install

Use the copy-paste commands in **[Install](#install)** above, or download the latest signed release directly from **[GitHub Releases](https://github.com/Jeelo-byte/tamumux/releases/latest)**:

- **Windows x64**: Run `TamuMux-Setup-<version>-windows-amd64.exe` (per-user install to `%LOCALAPPDATA%\Programs\TamuMux`, Start Menu shortcuts, optional PATH & login startup), extract the portable `.zip`, or install via the WinGet manifests (`winget-manifests-<version>.tar.gz` / `packaging/winget/`).
- **macOS arm64**:
  - Install with Homebrew (`brew tap jeelo-byte/tamumux https://github.com/Jeelo-byte/tamumux.git && brew install --cask jeelo-byte/tamumux/tamumux`), open `TamuMux-<version>-macos-arm64.dmg` and drag `TamuMux.app` into `Applications`, install `.pkg`, or extract the CLI `.tar.gz`.
  - Because macOS releases are ad-hoc signed (not Apple-notarized), clear the browser quarantine attribute once before first launch: `xattr -dr com.apple.quarantine /Applications/TamuMux.app` (or allow in **System Settings → Privacy & Security → Open Anyway**).
- **Linux x64**: Install `tamumux_<version>_amd64.deb` (`sudo apt install -y ./tamumux_<version>_amd64.deb`), make `TamuMux-<version>-linux-amd64.AppImage` executable (`chmod +x` and run), or extract the headless CLI `.tar.gz`.

### 2. Configure & Connect OpenCode (Terminal-Only Example)

```bash
# Start the background service
tamumux start

# Add accounts for both TAMU daily budgets
# One TAMU API key unlocks both Commercial Cloud ($20/day) and TAMUS Hosted ($100/day);
# TamuMux uses one account per bucket so each daily budget is tracked and enforced separately.
tamumux accounts add "TAMU Commercial" \
  --bucket commercial_cloud \
  --base-url https://chat-api.tamu.ai \
  --prefix /openai \
  --tools --responses --stream
tamumux accounts add "TAMU Hosted" \
  --bucket tamus_hosted \
  --base-url https://chat-api.tamu.ai \
  --prefix /openai \
  --tools --responses --stream

# Store the SAME personal TAMU key on both accounts strictly in your OS vault via stdin (never in argv)
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <commercial-account-id> tamu-commercial --key-stdin
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <hosted-account-id> tamu-hosted --key-stdin

# Verify read-only model discovery across both budgets (63+ live TAMU models)
tamumux keys test <credential-id>
tamumux models refresh

# Safely merge TamuMux + read-only plugin into OpenCode (preserves comments & other providers)
tamumux opencode install --model claude-haiku-4-5

# Export your stable local loopback key for OpenCode (not your upstream TAMU key)
export TAMUMUX_LOCAL_API_KEY="$(tamumux keys local-copy)"
```

> Or open **TamuMux Desktop** (no terminal required) or run bare `tamumux` for the interactive keyboard TUI — Quick Add sets up both Commercial Cloud and TAMUS Hosted buckets automatically with one key.

---

## Security & Privacy Guarantees

- **Strict loopback binding**: The inference listener binds exclusively to `127.0.0.1:<port>` with constant-time bearer/`x-api-key` auth, strict `Host` validation, browser `Origin` restrictions, no redirects, and an explicit 4-endpoint allowlist (`/v1/models`, `/v1/chat/completions`, `/v1/responses`, `/v1/messages`).
- **Separated control plane**: Management operations are never exposed on HTTP or LAN — only over user-restricted IPC (Windows Named Pipe with current-user SDDL DACL; Unix domain socket with verified `0700`/`0600` non-symlink ownership checks) plus a per-daemon control token.
- **Zero prompt or secret persistence**: Prompts, outputs, raw upstream 422 inputs, and API keys are never written to SQLite, WAL, audit logs, diagnostics, or CSV/JSON exports.
- **Single-owner isolation by default (opt-in experimental pooling)**: By default, TAMU profiles are isolated per owner and multiple keys pointing to the same bucket share one budget without inflating weight or allowance. An opt-in **Experimental Multi-Account Pooling** flag (`experimental_multi_account_pool`) allows balancing and failing over across multiple accounts and keys simultaneously, with an explicit warning that pooling keys across multiple TAMU accounts may violate Texas A&M acceptable-use policies.
- **Read-only OpenCode plugin**: The bundled `opencode-tamumux` plugin provides gateway health checks and `/tamumux-status` while enforcing a strict read-only command allowlist so model-callable tools can never mutate keys, accounts, or updates.
- **Verified updates**: Official releases pin an Ed25519 public key at build time and verify manifest signature, semver anti-downgrade, platform target, byte size, and SHA-256 checksum before installing. Portable archives, AppImages and directly updated macOS bundles support automatic rollback on failed health checks. Native package managers handle their own recovery.

---

## Repository Structure

| Path | Description |
|---|---|
| [cmd/tamumuxd/](cmd/tamumuxd/) | Shared single-instance background daemon & authenticated IPC control plane |
| [cmd/tamumux/](cmd/tamumux/) | Standalone CLI & Bubble Tea TUI entrypoint |
| [cmd/tamumux-updater/](cmd/tamumux-updater/) | Cross-platform locked-file swap, rollback, and Ed25519 manifest signing helper |
| [cmd/mocktamu/](cmd/mocktamu/) | Configurable offline mock TAMU server for zero-spend development & demos |
| [desktop/](desktop/) | Native Wails v2 desktop host + React/TypeScript/Vite frontend (6 views + Vitest/axe tests) |
| [internal/gateway/](internal/gateway/) | Loopback HTTP inference server, OpenAI/TAMU mapping, byte-transparent SSE observer |
| [internal/router/](internal/router/) | Usage-aware / priority / WRR routing engine, isolation, cooldowns, queue & simulator |
| [internal/store/](internal/store/) | Single-writer pure-Go SQLite (`modernc.org/sqlite`) WAL repository |
| [internal/accounting/](internal/accounting/) | `America/Chicago` DST window clock, microdollar pricing, snapshots & sanitized exports |
| [internal/vault/](internal/vault/) | Windows Credential Manager, macOS Keychain, Linux Secret Service & AES-256-GCM fallback |
| [internal/ipc/](internal/ipc/) | Named Pipes / Unix domain sockets, single-instance locking, control auth & SSE bus |
| [internal/integrations/](internal/integrations/) | JSONC/YAML comment-preserving OpenCode, Continue, Cline, Generic & Cursor handlers |
| [internal/updater/](internal/updater/) | Ed25519 release verifier, staging, stream drain, WAL-aware snapshots & rollback |
| [internal/widgets/](internal/widgets/) | Shared live usage formatters & Atoll Dynamic Island JSON-RPC client (`ws://127.0.0.1:9020`) |
| [plugins/opencode-tamumux/](plugins/opencode-tamumux/) | Companion TypeScript OpenCode v2 plugin + `/tamumux-status` slash command |
| [packaging/](packaging/) | Windows Inno Setup + WinGet manifests, macOS `.app`/`.dmg`/`.pkg` + Homebrew Cask, Linux `.deb`/`.AppImage` build scripts |
| [.github/workflows/](.github/workflows/) | SHA-pinned PR CI and gated tagged Release workflows |

---

## Documentation

- **[Changelog](CHANGELOG.md)** — Release history and upgrade notes
- **[Quick Start & Terminal-Only Setup](docs/QUICKSTART.md)** — GUI onboarding, headless CLI setup, Claude Code / Codex / Zed / Aider / OpenCode setup, Anthropic & OpenAI curl examples, offline mock demo, and opt-in live smoke test
- **[Keyboard Reference](docs/KEYBOARD.md)** — Complete shortcuts for both the Bubble Tea TUI and Desktop GUI
- **[Troubleshooting & Recovery](docs/TROUBLESHOOTING.md)** — Port collisions, OS vaults, DST clocks, Cursor localhost limitation, OpenCode recovery, and update rollback
- **[Security Policy](SECURITY.md)** — Vulnerability disclosure, loopback/IPC threat model, and vault guarantees
- **[Maintainer Release & Signing Guide](docs/RELEASE.md)** — Ed25519 manifest trust setup, macOS Developer ID signing & notarization, Windows Authenticode, and Linux package verification
- **[Verification Matrix & Security Hardening Record](PROGRESS.md)** — Cross-platform test matrix and resolved security review items

---

## Building from Source

```bash
# Run full Go test suite & static checks
go vet ./...
go test -race -count=1 ./...

# Build & test OpenCode plugin
cd plugins/opencode-tamumux && npm run build && npm test

# Build & test Desktop GUI frontend
cd desktop/frontend && npm ci && npm run build && npm test
```

```powershell
# Build Windows binaries + Inno Setup installer + portable zip
powershell -ExecutionPolicy Bypass -File packaging/scripts/build-windows.ps1
```

```bash
# Build native macOS arm64 (.app, .dmg, .pkg, CLI tarball)
bash packaging/macos/build-macos.sh

# Build native Linux x64 (.deb, .AppImage / AppDir, CLI tarball)
bash packaging/linux/build-linux.sh
```

---

## Disclaimer & License

TamuMux is an independent, unofficial open-source project and is **not affiliated with, endorsed by, or supported by Texas A&M University** or the Texas A&M University System. Users are responsible for complying with Texas A&M acceptable use policies when using `chat-api.tamu.ai`.

Licensed under the [MIT License](LICENSE).
