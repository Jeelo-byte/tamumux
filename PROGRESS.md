# TamuMux v2 Implementation Progress & Verification Record

> Persistent resumable record of architecture decisions, agent assignments, device matrix, test evidence, artifacts, security review fixes, and remaining user-authorized steps.

## 1. Connected Device & Test Distribution Matrix

| Device Alias | OS / Arch | Commit | Jobs Run | Result | Artifacts / Evidence | Skipped Checks & Why |
|---|---|---|---|---|---|---|
| `win-local` (`DESKTOP-VG2SP8B`) | Windows 11 x64 | working tree atop `2f56c9b` | `gofmt`, `go vet`, `go test -count=1 ./...` (all 14 packages), `plugins/opencode-tamumux` build+test (5/5), `desktop/frontend` build+Vitest+axe (13/13), Inno Setup 7.1.1 compile, fresh install (spaces + non-ASCII path), live Wails v2 GUI launch & PNG screenshot, daemon-survives-close, repair install preserving local key, clean uninstall preserving DB, real `opencode v2.6.7` streaming + tool round trip demo | **PASS** | `dist/TamuMux-Setup-2.0.0-dev-windows-amd64.exe` (12.6 MB), `dist/TamuMux-2.0.0-dev-windows-amd64-portable.zip` (15.0 MB), `dist/SHA256SUMS-windows.txt`, Windows GUI screenshot captured & inspected (`TamuMux — profile win-gui`) | Authenticode production signing (unsigned `2.0.0-dev`, gated on signing cert); live TAMU API calls (no spend without explicit authorization) |
| `wsl-ubuntu` (local WSL2) | Linux x64 (`6.6.87.2-WSL2`) | working tree atop `2f56c9b` | `go test -race -count=1 ./internal/... ./cmd/...` (all 14 packages), `packaging/linux/build-linux.sh` (`.deb`, `AppDir.tar.gz`, CLI `.tar.gz`), `dpkg-deb --info`, live Unix-socket `tamumuxd` + `tamumux` status/doctor/stop smoke test | **PASS** | `dist/tamumux_2.0.0-dev_amd64.deb` (7.6 MB), `dist/TamuMux-2.0.0-dev-linux-amd64.AppDir.tar.gz` (10.5 MB), `dist/TamuMux-2.0.0-dev-linux-amd64-cli.tar.gz` (10.5 MB), `dist/SHA256SUMS-linux.txt` | Native Linux Wails desktop binary & GUI screenshot (`libwebkit2gtk-4.1-dev` and `appimagetool` absent in WSL2 without sudo; configured in `.github/workflows/release.yml`) |
| `mac-linked` (`MacBook Pro` via T3 environment link) | macOS `27.2.1` arm64 (Xcode 27.2, Go 1.25.7, Node v25.6.0) | `1862762` + `build-macos.sh` fix | Native `go vet`, `go test -race` (15/15 packages, 204/204 PASS), `plugins/opencode-tamumux` (5/5), `desktop/frontend` (13/13), native `TamuMux.app`/`.dmg`/`.pkg`/`-cli.tar.gz` signed with `Apple Development`, `codesign --verify --deep --strict`, APFS layout check, isolated Unix-socket daemon + `doctor`/`status`, native GUI launch + 5s liveness + daemon-survives-GUI-close | **PASS** | `TamuMux-2.0.0-dev-macos-arm64.dmg` (14.8 MB), `TamuMux-2.0.0-dev-macos-arm64.pkg` (13.4 MB), `TamuMux-2.0.0-dev-macos-arm64-cli.tar.gz` (9.8 MB), `SHA256SUMS-macos.txt` (3/3 OK) | Headless `screencapture -x` blocked by macOS Screen Recording permission in remote session; Apple Developer ID notarization awaits paid Developer Program cert (ad-hoc / `Apple Development` signing verified) |

## 2. Subscription Agents & Contribution Log

| Track | Provider / Model | Owned Scope | Verification Results |
|---|---|---|---|
| Lead | Antigravity (`gemini-4-neon`) | Shared contracts (`internal/api`, `internal/config`, `internal/vault`, `internal/ipc`, `internal/autostart`, `internal/version`), `plugins/opencode-tamumux`, `cmd/tamumuxd`, integration, Windows/WSL2 packaging & installer lifecycle tests, GUI screenshot verification, docs | All 14 Go packages + `cmd/tamumuxd` E2E + Windows installer lifecycle + WSL2 `-race` passing |
| Track A | Codex (`gpt-6.3-astra`) | `internal/mocktamu/`, `cmd/mocktamu/`, `internal/gateway/` | 27/27 tests passing (Windows + WSL2 `-race`) |
| Track B + Security Fix Pass 1 | Cursor (`claude-opus-5-6`) | `internal/store/`, `internal/accounting/`, `internal/router/` + store/router/gateway security hardening | 79 top-level tests + 27 subtests passing (17 new security regression tests), `go vet` clean |
| Track C + Security Fix Pass 2 | Codex (`gpt-6.2-sol`) | `internal/integrations/`, `internal/tui/`, `internal/cli/`, `cmd/tamumux/` + plugin/diff secret redaction | 15+ tests + 5/5 OpenCode plugin tests + real `opencode v2.6.7` E2E demo passing |
| Track D + Security Fix Pass 3 | Cursor (`grok-4.7`) | `internal/updater/`, `cmd/tamumux-updater/`, `packaging/`, `.github/workflows/` + updater/packaging hardening | 28/28 tests passing (`internal/updater` + `cmd/tamumux-updater`), `go vet` clean |
| Track E | Antigravity (`claude-opus-5-5`, initial) -> Cursor (`grok-4.7`, continuation after Antigravity 3P quota limit) | `desktop/` (Wails v2 Go host + React/TypeScript/Vite frontend + 6 views + parity/axe tests) | 0 TS/Vite errors, 13/13 Vitest parity & accessibility tests passing, native Windows GUI built & screenshotted |
| Independent Reviewer | Codex (`gpt-6.3-astra`, fresh review delegate) | Adversarial security & correctness review across secrets, duplicate charges, TAMU isolation, IPC, updater, packaging | Identified High/Medium findings; all critical/high findings resolved and regression-tested |

## 3. Security Review Findings Resolved

1. **Owner & credential immutability + upstream URL lock** (`internal/store/config.go`, `cmd/tamumuxd/control.go`): `Account.OwnerID` and `Credential.AccountID` are immutable; changing `Account.BaseURL` is rejected while stored credentials exist; saving an existing owner never overwrites existing budget settings.
2. **TAMU allowance uniqueness** (`internal/store/config.go`): Account and bucket provider types must match; individual TAMU owners get strictly canonical `commercial_cloud` / `tamus_hosted` / `unknown` buckets.
3. **Hard-cap reservation accuracy** (`internal/router/`, `internal/gateway/generate.go`): Reservations computed per resolved candidate model/bucket with conservative 32,768-token output reserve when output limit is omitted under hard caps.
4. **Future snapshot rejection** (`internal/store/ledger.go`): Rejects snapshots >2m in the future and bounds `LatestSnapshot` by `<= now`.
5. **OpenCode plugin & diff secret protection** (`plugins/opencode-tamumux/src/index.ts`, `internal/integrations/edit.go`): Strict read-only command allowlist blocks `tamumux keys local-copy` and all mutating commands; preview diffs redact third-party secrets before IPC/stdout; plugin discovery restricted to trusted install paths.
6. **Vault & Unix IPC hardening** (`internal/vault/`, `internal/ipc/transport_unix.go`, `cmd/tamumuxd/daemon.go`): Local bearer key rotated ONLY on confirmed `vault.ErrNotFound`; encrypted file vault fails closed on malformed master key or nonce; Unix IPC verifies owner-only non-symlink directory and socket UID before dialing.
7. **Updater & packaging hardening** (`internal/updater/`, `cmd/tamumux-updater/`, `packaging/`): Fixed macOS case-insensitive APFS `tamumux`/`TamuMux` collision (`Contents/MacOS/TamuMux` + `Contents/Helpers/tamumux*`); WAL-aware rollback data-loss detection; SHA-256 re-verification in `ApplyPlan`/`RollbackPlan`; detached helper handoff + `Resume` on post-drain failure; channel check in `Apply`; `--private-key` removed from CLI argv; redirect host allowlist; Inno Setup uninstall deletes only owned `plugins\opencode-tamumux` and tracks `AddedToPath`.

## 4. Completion Gates Status

| Gate | Status | Evidence |
|---|---|---|
| GUI changes account, CLI edits cap, TUI verifies both (shared live state + headless) | **PASS** | `cmd/tamumuxd/daemon_test.go`, `desktop/frontend/src/App.test.tsx`, `internal/tui` tests |
| Multiple eligible mock accounts, one IDE key, no cross-owner TAMU routing | **PASS** | `internal/router/router_test.go` (`TestIndividualTAMUOwnersAreNeverPooled`, `TestTAMUPoolRequiresApproval`, `TestOrgPoolDistributesByStrategy`, `TestKeysAreGroupedByBucketBeforeScoring`) |
| Native Windows x64 installer, GUI screenshot, repair, launch, uninstall | **PASS** | `dist/TamuMux-Setup-2.0.0-dev-windows-amd64.exe`, fresh install into spaces + non-ASCII dir, live GUI screenshot verified, daemon survived GUI close, repair preserved local key, clean uninstall preserved user DB |
| Native Linux x64 `.deb`, AppDir, CLI tarball, `-race` tests & daemon smoke | **PASS** | WSL2 Ubuntu: all 14 packages `-race` green, `dist/tamumux_2.0.0-dev_amd64.deb` verified with `dpkg-deb --info`, live Unix-socket CLI/daemon smoke test passed |
| Native macOS arm64 `.app`/`.dmg`/`.pkg`, `-race` tests & GUI launch | **PASS (headless screenshot OS-gated)** | MacBook Pro (`darwin/arm64`): 204/204 `-race` tests, 5/5 plugin, 13/13 frontend, signed `.app`/`.dmg`/`.pkg`/CLI tarball, `codesign --verify --deep --strict`, native GUI 5s liveness + daemon survived GUI close (`screencapture` blocked by macOS Screen Recording permission in remote session) |
| Live TAMU API smoke test (user-authorized) | **PASS** | Live `https://chat-api.tamu.ai`: discovered 63 models (fixed real Open WebUI omitted `"object":"list"` envelope), passed chat completions (`claude-haiku-4-5`, `gpt-4.1-nano`), SSE streaming, tool call, `/v1/responses`, real `opencode v2.6.7` live query (`"Gig em"`), and full privacy audit (`False` across DB/WAL/status/audit/export/opencode.json) |
| OpenCode install twice, stream, tool call, remove | **PASS** | `internal/integrations/manager_test.go` + live `tamumux.exe opencode demo --json` against real `opencode v2.6.7` (`streamed=true, tool_round_trip=true, completion_requests=3, plugin_loaded=true`) |
| Invalid key, shared 429, quota, reset, all unavailable | **PASS** | `internal/gateway` (30 tests) + `internal/router` (26 tests) |
| Disconnect, fragmented SSE, split UTF-8, concurrent clients | **PASS** | `internal/gateway` + `internal/mocktamu` tests (Windows + Linux `-race`) |
| Missing usage, unknown price, snapshots ($14 - $0.60 = $13.40; $12.90 supersede) & DST (23h/25h) | **PASS** | `internal/accounting` + `internal/store` tests |
| Upgrade, signature failure, interrupted download, failed migration rollback | **PASS** | `internal/updater` + `cmd/tamumux-updater` (28 tests) |
| Privacy (canary secrets, prompt text, raw 422 inputs absent from logs/DB/WAL/exports/diagnostics) | **PASS** | `cmd/tamumuxd/daemon_test.go`, `internal/gateway/ledger_test.go`, `internal/integrations` diff redaction test |

## 5. Remaining User-Authorized Verification Commands

1. **Native macOS arm64 build, tests, `.dmg`/`.pkg`, and GUI screenshot (on `MacBook Pro` after pushing to remote or copying commit)**:
   ```bash
   git clone <repo-url> /tmp/tamumux-mac && cd /tmp/tamumux-mac
   go test -race -count=1 ./internal/... ./cmd/...
   (cd plugins/opencode-tamumux && npm run build && npm test)
   (cd desktop/frontend && npm ci && npm run build && npm test)
   VERSION=2.0.0-dev CHANNEL=dev bash packaging/macos/build-macos.sh
   # Launch isolated profile & capture screenshot:
   TAMUMUX_HOME=/tmp/tamumux-mac-qa TAMUMUX_VAULT=file open -n dist/macos-arm64/TamuMux.app --args --profile mac-gui
   sleep 4 && screencapture -x /tmp/tamumux-mac-gui.png
   ```
2. **Native Linux Desktop GUI binary & AppImage (on Ubuntu with sudo/CI)**:
   ```bash
   sudo apt-get update && sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev pkg-config
   bash packaging/linux/build-linux.sh
   ```
3. **Production Signed Release**: Configure `RELEASE_ED25519_PRIVATE_KEY` and `UPDATE_PUBLIC_KEY_HEX` in the protected GitHub `release` environment (see `docs/RELEASE.md`), then push a signed tag `v2.0.0`.
4. **Opt-in Live TAMU Smoke Test**: Follow `docs/QUICKSTART.md` (starts with read-only `GET /openai/models` discovery).
