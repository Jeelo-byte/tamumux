# Changelog

All notable changes to TamuMux are documented in this file.

## [2.2.0] - 2026-12-22

### Added
- **Anthropic Messages API (`POST /v1/messages`)**: Native loopback translation from Anthropic Messages requests (system blocks, text/image/tool_use/tool_result turns, streaming SSE `message_start`/`content_block_delta`/`message_stop`, `x-api-key` and Bearer auth, Anthropic-shaped errors) to TAMU's `/openai/chat/completions` through the shared router, budget ledger, and audit pipeline.
- **Redesigned Desktop GUI & Unified Dashboard**: Fluid dark/light redesign across all 6 views with a dashboard-first Overview showing live token counters, overall spend, connected account counts, budget gauges with reset countdowns, and **account-by-account usage/limit cards**.
- **Usage Analytics Charts**: Dependency-free accessible SVG daily spend/token trend charts (`by_day`) and model/account share bars in the Usage view.
- **TUI Live Token Counter & Dashboard**: Upgraded 80×24 monochrome-safe Bubble Tea Overview with live today's tokens (`in / out / total`), overall spend, ASCII budget progress bars, and selectable per-account usage/limit/reset breakdown rows.
- **One-Click IDE & CLI Integrations**: Added safe, comment-preserving config setup, diff previews, verification, and clean disconnect for **Claude Code** (`~/.claude/settings.json`), **Codex CLI** (`~/.codex/config.toml`), **Zed** (`~/.config/zed/settings.json`), **Aider** (`~/.aider.conf.yml`), and **Roo Code / Kilo Code**, alongside OpenCode (with plugin), Continue, Cline, Generic, and Cursor.
- **macOS Menu Bar & Atoll Dynamic Island Live Activity**: Native macOS `NSStatusItem` live usage menu bar indicator (`TMX $X left` / live tokens + quick actions) and optional **AtollRPC** (`ws://127.0.0.1:9020`) Dynamic Island Live Activity integration, both toggleable in Settings.
- **Package Manager & Linux AppImage Distribution**: Real executable Linux `.AppImage` builds in CI (via pinned `appimagetool` with `APPIMAGE_EXTRACT_AND_RUN=1`), Homebrew Cask (`tamumux.rb`) generation, and WinGet 1.6 multi-file manifest bundles (`winget-manifests-<version>.tar.gz`) attached to GitHub Releases.

### Fixed
- Fixed router endpoint capability checks to accept `/v1/messages` alongside `/v1/chat/completions` and `/v1/responses`.
- Updated external package-manager detection in `internal/updater` for `winget` (`winget upgrade Jeelo-byte.TamuMux`) and `homebrew` (`brew upgrade --cask tamumux`, mapped to `dmg` artifacts).
- Added `TAMUMUX_UPDATE_MANIFEST_URL` support in `tamumuxd` for isolated local E2E updater verification.

## [2.1.0] - 2026-12-22

### Added
- Quick API key management flows across Desktop GUI, TUI, and CLI.
- One-click OpenCode + read-only companion plugin setup with live runtime env synchronization.
- Expanded TUI parity for account/key CRUD and integration management.

## [2.0.0] - 2026-12-22

### Added
- Initial v2 cross-platform release: shared `tamumuxd` background daemon, loopback OpenAI-compatible gateway (`/v1/models`, `/v1/chat/completions`, `/v1/responses`), SQLite WAL ledger with `America/Chicago` DST budget windows, OS credential vaults, Wails v2 desktop app, Bubble Tea TUI, scriptable CLI, Ed25519-signed updater, and Windows/macOS/Linux native packaging.
