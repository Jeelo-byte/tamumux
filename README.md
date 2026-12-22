<div align="center">

<img src="assets/icon.png" width="96" height="96" alt="TamuMux logo">

# TamuMux

**Cross-platform local AI gateway, desktop app, interactive TUI, and CLI for Texas A&M University (`chat-api.tamu.ai`) and local OpenAI-compatible IDEs.**

[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Desktop](https://img.shields.io/badge/Desktop-Wails%20v2%20%2B%20React-db2777)](desktop/)
[![Platforms](https://img.shields.io/badge/Platforms-Windows%20x64%20%7C%20macOS%20arm64%20%7C%20Linux%20x64-111827)](packaging/)
[![Security](https://img.shields.io/badge/Loopback%20Only-127.0.0.1-16a34a)](docs/TROUBLESHOOTING.md)

</div>

---

## Why TamuMux?

Point your IDE (OpenCode, Continue, Cline, or any local OpenAI-compatible client) at **one stable local URL** (`http://127.0.0.1:4000/v1`) and **one persistent local key**. TamuMux runs a single shared per-user background gateway (`tamumuxd`) that:

- **Keeps secrets strictly in your OS vault** — Windows Credential Manager, macOS Keychain, or Linux Secret Service (with an AES-256-GCM encrypted fallback for headless servers). Upstream keys, prompts, and model outputs never touch SQLite, logs, diagnostics, exports, or IDE config files.
- **Gives full GUI, TUI, and CLI parity** — Manage accounts, keys, routing rules, daily budgets, IDE connections, activity logs, and signed updates from the native desktop window (`tamumux-desktop`), the 80×24 keyboard TUI (`tamumux`), or scriptable `--json` CLI commands. Every interface shares live state over authenticated user-only IPC (Windows Named Pipes / Unix domain sockets + SSE).
- **Respects TAMU's real allowance structure** — Tracks Commercial Cloud (`$20/day`) and TAMUS Hosted (`$100/day`) budgets separately with DST-aware `00:00 America/Chicago` resets, manual balance reconciliation snapshots, exact integer-microdollar pricing (missing prices stay `unknown`, never `$0`), and strict single-owner TAMU isolation.
- **Streams transparently without silent retries** — Byte-transparent SSE streaming with backpressure, cancellation, tool call deltas, `/v1/responses` continuation pinning, zero replay after output, and honest error reporting.
- **Survives closing any UI** — Closing the desktop app or TUI leaves `tamumuxd` serving your IDE cleanly in the background.

---

## Architecture

```mermaid
flowchart LR
    IDE["IDEs & Local Clients<br/>(OpenCode, Continue, Cline, curl)"] -->|"http://127.0.0.1:4000/v1<br/>Local Bearer Key"| INF["Loopback Inference Listener"]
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
| **Overview** | Start/stop service, port, copy URL & local key (with warning), live request feed, active route & reason, Commercial ($20) & TAMUS Hosted ($100) budget bars with provenance & reset countdowns | 80×24 monochrome-safe dashboard, live SSE refresh, reset clocks | `tamumux start`, `stop`, `status`, `doctor`, `keys local-copy` |
| **Accounts & Keys** | Group by owner/bucket, add/rename/test/replace/enable/pause/reorder/remove, masked secret input (never reveals saved secrets), local-removal vs upstream-revocation confirmation | Full keyboard CRUD (`a`, `t`, `e`/`p`, `d`), masked secret entry, confirmations | `tamumux accounts ...`, `tamumux keys add --key-stdin`, `test`, `replace`, `remove` |
| **Routing & Limits** | Usage-aware / priority / weighted round-robin strategies, weights, concurrency caps, opt-in hard caps, allowlists, fallback consent, interactive **Dry-Run Route Simulator** | Policy editor, model list, route simulation | `tamumux routes show/set/simulate`, `tamumux limits show/set/snapshot`, `tamumux models list/refresh/price-set` |
| **Usage & Reconciliation** | Today / Month / 30d / Custom date breakdowns by model, alias, account, bucket & client; manual balance reconciliation; sanitized CSV/JSON export | Usage summaries + manual snapshot entry (`s`) | `tamumux usage show/reconcile/export` |
| **IDE Connections** | Auto-detect OpenCode, Continue, Cline, Generic & Cursor notice; safe merge, verify self-test vs confirmed client traffic, repair & disconnect | Integration status & quick actions | `tamumux opencode install/status/remove/demo`, `tamumux connect/disconnect` |
| **Activity & Updates** | Live redacted decision stream, search, retention, login startup toggle, Doctor diagnostics, Ed25519 signed updates & rollback | Live redacted event log (`/` search), update check/apply/rollback | `tamumux events list/follow`, `tamumux update check/apply/rollback` |

---

## Quick Start

### 1. Install
- **Windows x64**: Run `TamuMux-Setup-<version>-windows-amd64.exe` (per-user install to `%LOCALAPPDATA%\Programs\TamuMux`, Start Menu shortcuts, optional PATH & login startup) or extract the portable `.zip`.
- **macOS arm64**: Open `TamuMux-<version>-macos-arm64.dmg` (drag `TamuMux.app` to `Applications`), run `.pkg`, or extract the CLI `.tar.gz`. For ad-hoc-signed (unnotarized) builds downloaded via a browser, clear quarantine once before opening: `xattr -dr com.apple.quarantine /Applications/TamuMux.app` (or allow in **System Settings → Privacy & Security → Open Anyway**).
- **Linux x64**: Install `tamumux_<version>_amd64.deb`, use the AppDir/AppImage bundle, or extract the headless CLI `.tar.gz`.

### 2. Configure & Connect OpenCode (Terminal-Only Example)

```bash
# Start the background service
tamumux start

# Add your personal TAMU Commercial Cloud account
tamumux accounts add "TAMU Commercial" \
  --bucket commercial_cloud \
  --base-url https://chat-api.tamu.ai \
  --prefix /openai \
  --tools --responses --stream

# Store your personal TAMU key strictly in your OS vault via stdin (never in argv)
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <account-id> tamu-personal --key-stdin

# Verify read-only model discovery (63+ live TAMU models)
tamumux keys test <credential-id>
tamumux models refresh

# Safely merge TamuMux + read-only plugin into OpenCode (preserves comments & other providers)
tamumux opencode install --model claude-haiku-4-5

# Export your stable local loopback key for OpenCode (not your upstream TAMU key)
export TAMUMUX_LOCAL_API_KEY="$(tamumux keys local-copy)"
```

> Or open **TamuMux Desktop** (no terminal required) or run bare `tamumux` for the interactive keyboard TUI.

---

## Security & Privacy Guarantees

- **Strict loopback binding**: The OpenAI-compatible listener binds exclusively to `127.0.0.1:<port>` with constant-time bearer auth, strict `Host` validation, browser `Origin` restrictions, no redirects, and an explicit 3-endpoint allowlist (`/v1/models`, `/v1/chat/completions`, `/v1/responses`).
- **Separated control plane**: Management operations are never exposed on HTTP or LAN — only over user-restricted IPC (Windows Named Pipe with current-user SDDL DACL; Unix domain socket with verified `0700`/`0600` non-symlink ownership checks) plus a per-daemon control token.
- **Zero prompt or secret persistence**: Prompts, outputs, raw upstream 422 inputs, and API keys are never written to SQLite, WAL, audit logs, diagnostics, or CSV/JSON exports.
- **TAMU allowance isolation**: Individual TAMU profiles are isolated per owner and vault namespace. Multiple keys pointing to the same bucket share one budget without inflating weight or allowance.
- **Read-only OpenCode plugin**: The bundled `opencode-tamumux` plugin provides gateway health checks and `/tamumux-status` while enforcing a strict read-only command allowlist so model-callable tools can never mutate keys, accounts, or updates.
- **Verified updates**: Official releases pin an Ed25519 public key at build time and verify manifest signature, semver anti-downgrade, platform target, byte size, and SHA-256 checksum before swapping binaries, with automatic rollback on failed health checks.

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
| [plugins/opencode-tamumux/](plugins/opencode-tamumux/) | Companion TypeScript OpenCode v2 plugin + `/tamumux-status` slash command |
| [packaging/](packaging/) | Windows Inno Setup, macOS `.app`/`.dmg`/`.pkg`, Linux `.deb`/AppDir build scripts |
| [.github/workflows/](.github/workflows/) | SHA-pinned PR CI and gated tagged Release workflows |

---

## Documentation

- **[Quick Start & Terminal-Only Setup](docs/QUICKSTART.md)** — GUI onboarding, headless CLI setup, generic IDE snippet, offline mock demo, and opt-in live smoke test
- **[Keyboard Reference](docs/KEYBOARD.md)** — Complete shortcuts for both the Bubble Tea TUI and Desktop GUI
- **[Troubleshooting & Recovery](docs/TROUBLESHOOTING.md)** — Port collisions, OS vaults, DST clocks, Cursor localhost limitation, OpenCode recovery, and update rollback
- **[Maintainer Release & Signing Guide](docs/RELEASE.md)** — Ed25519 manifest trust setup, macOS Developer ID signing & notarization, Windows Authenticode, and Linux package verification
- **[Implementation Progress & Verification Matrix](PROGRESS.md)** — Detailed test results, device matrix, and security hardening record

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

# Build native Linux x64 (.deb, AppDir, CLI tarball)
bash packaging/linux/build-linux.sh
```
