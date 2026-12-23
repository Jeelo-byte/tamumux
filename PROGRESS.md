# TamuMux Verification Matrix & Security Hardening Record

> Cross-platform verification evidence, resolved security audit findings, and release validation record across Windows, macOS, and Linux.

## 1. Cross-Platform Verification Matrix

| Environment | OS / Arch | Verification Run | Result | Artifacts / Evidence | Notes |
|---|---|---|---|---|---|
| Windows x64 host | Windows 11 x64 | `gofmt`, `go vet`, `go test -count=1 ./...` (all 16 packages), `plugins/opencode-tamumux` build+test (5/5), `desktop/frontend` build+Vitest+axe (28/28), Inno Setup compile, fresh install (spaces + non-ASCII path), live Wails v2 GUI launch, daemon-survives-close, repair install preserving local key, clean uninstall preserving DB, real `opencode v2.6.7` streaming + tool round trip demo | **PASS** | `TamuMux-Setup-<version>-windows-amd64.exe`, `TamuMux-<version>-windows-amd64-portable.zip`, `winget-manifests-<version>.tar.gz`, `SHA256SUMS.txt` | Unsigned Windows builds (Authenticode signing deferred) |
| Linux x64 (Ubuntu / WSL2 & GitHub Actions) | Linux x64 | `go test -race -count=1 ./...` (all 16 packages), `packaging/linux/build-linux.sh` (`.deb`, `.AppImage` via pinned `appimagetool 1.9.1`, CLI `.tar.gz`), `dpkg-deb --info`, live Unix-socket `tamumuxd` + `tamumux` status/doctor/stop smoke test | **PASS** | `tamumux_<version>_amd64.deb`, `TamuMux-<version>-linux-amd64.AppImage`, `TamuMux-<version>-linux-amd64-cli.tar.gz`, `SHA256SUMS.txt` | Full GTK/WebKit2GTK desktop binary built in Linux CI |
| macOS arm64 | macOS arm64 | Native `go vet`, `go test -race` (all packages PASS), `plugins/opencode-tamumux` (5/5), `desktop/frontend` (28/28), native Cocoa `NSStatusItem` menu bar build, `TamuMux.app`/`.dmg`/`.pkg`/`-cli.tar.gz`, `codesign --verify --deep --strict`, APFS layout check, isolated Unix-socket daemon + `doctor`/`status`, native GUI launch + daemon-survives-GUI-close | **PASS** | `TamuMux-<version>-macos-arm64.dmg`, `TamuMux-<version>-macos-arm64.pkg`, `TamuMux-<version>-macos-arm64-cli.tar.gz`, `tamumux.rb`, `SHA256SUMS.txt` | Ad-hoc signed releases (Apple Developer ID notarization deferred; DMG includes `Applications` symlink + quarantine instructions) |

## 2. Security Audit Findings Resolved

1. **Owner & credential immutability + upstream URL lock** (`internal/store/config.go`, `cmd/tamumuxd/control.go`): `Account.OwnerID` and `Credential.AccountID` are immutable; changing `Account.BaseURL` is rejected while stored credentials exist; saving an existing owner never overwrites existing budget settings.
2. **TAMU allowance uniqueness** (`internal/store/config.go`): Account and bucket provider types must match; individual TAMU owners get strictly canonical `commercial_cloud` / `tamus_hosted` / `unknown` buckets.
3. **Hard-cap reservation accuracy** (`internal/router/`, `internal/gateway/generate.go`): Reservations computed per resolved candidate model/bucket with conservative 32,768-token output reserve when output limit is omitted under hard caps.
4. **Future snapshot rejection** (`internal/store/ledger.go`): Rejects snapshots >2m in the future and bounds `LatestSnapshot` by `<= now`.
5. **OpenCode plugin & diff secret protection** (`plugins/opencode-tamumux/src/index.ts`, `internal/integrations/edit.go`): Strict read-only command allowlist blocks `tamumux keys local-copy` and all mutating commands; preview diffs redact third-party secrets before IPC/stdout; plugin discovery restricted to trusted install paths.
6. **Vault & Unix IPC hardening** (`internal/vault/`, `internal/ipc/transport_unix.go`, `cmd/tamumuxd/daemon.go`): Local bearer key rotated ONLY on confirmed `vault.ErrNotFound`; encrypted file vault fails closed on malformed master key or nonce; Unix IPC verifies owner-only non-symlink directory and socket UID before dialing.
7. **Updater & packaging hardening** (`internal/updater/`, `cmd/tamumux-updater/`, `packaging/`): Fixed macOS case-insensitive APFS `tamumux`/`TamuMux` collision (`Contents/MacOS/TamuMux` + `Contents/Helpers/tamumux*`); WAL-aware rollback data-loss detection; SHA-256 re-verification in `ApplyPlan`/`RollbackPlan`; detached helper handoff + `Resume` on post-drain failure; channel check in `Apply`; `--private-key` removed from CLI argv; redirect host allowlist; Inno Setup uninstall deletes only owned `plugins\opencode-tamumux` and tracks `AddedToPath`.

## 3. Core Verification Gates

| Gate | Status | Evidence |
|---|---|---|
| Shared live state across GUI, TUI, and CLI (headless daemon) | **PASS** | `cmd/tamumuxd/daemon_test.go`, `desktop/frontend/src/App.test.tsx`, `internal/tui` tests |
| Multi-account routing with strict single-owner TAMU isolation | **PASS** | `internal/router/router_test.go` (`TestIndividualTAMUOwnersAreNeverPooled`, `TestTAMUPoolRequiresApproval`, `TestOrgPoolDistributesByStrategy`, `TestKeysAreGroupedByBucketBeforeScoring`) |
| Anthropic `/v1/messages` + OpenAI `/v1/*` parity (streaming, tools, `x-api-key` & Bearer auth) | **PASS** | `internal/gateway/anthropic_test.go`, `internal/router/router_test.go`, live streaming/non-streaming E2E |
| Native Windows x64 installer, repair, launch, uninstall | **PASS** | Fresh install into spaces + non-ASCII dir, daemon survived GUI close, repair preserved local key, clean uninstall preserved user DB |
| Native Linux x64 `.deb`, `.AppImage`, CLI tarball, `-race` tests & daemon smoke | **PASS** | All Go packages `-race` green, `dpkg-deb --info`, pinned `appimagetool 1.9.1`, live Unix-socket CLI/daemon smoke test |
| Native macOS arm64 `.app`/`.dmg`/`.pkg` + Cocoa menu bar + Atoll integration | **PASS** | `codesign --verify --deep --strict`, `internal/widgets/atoll_test.go`, native GUI liveness + daemon survived GUI close |
| Live TAMU API smoke test | **PASS** | Live `https://chat-api.tamu.ai`: discovered 63 models, passed chat completions, SSE streaming, tool call, `/v1/responses`, real `opencode` live query, and zero-leak privacy audit across DB/WAL/status/audit/export/config |
| One-click IDE & CLI integrations (`opencode`, `claude-code`, `codex`, `zed`, `aider`, `continue`, `cline`, `roo-code`) | **PASS** | `internal/integrations/manager_test.go`, `internal/integrations/client_config_test.go`, live `tamumux opencode demo --json` (`streamed=true, tool_round_trip=true, plugin_loaded=true`) |
| Failure handling (invalid key, shared 429, quota, reset, disconnect, fragmented SSE, split UTF-8, concurrency) | **PASS** | `internal/gateway`, `internal/router`, `internal/mocktamu` test suites |
| Accounting accuracy (missing usage, unknown price, manual snapshots, 23h/25h `America/Chicago` DST transitions) | **PASS** | `internal/accounting`, `internal/store` test suites |
| Signed Ed25519 updater, signature failure, interrupted download, E2E upgrade & rollback | **PASS** | `internal/updater` & `cmd/tamumux-updater` (28 tests) + live signed `2.1.0 -> 2.2.0` binary swap and `rollback --confirm-data-loss` |
| Privacy (canary secrets, prompt text, raw 422 inputs absent from logs/DB/WAL/exports/diagnostics) | **PASS** | `cmd/tamumuxd/daemon_test.go`, `internal/gateway/ledger_test.go`, `internal/integrations` diff redaction tests |
