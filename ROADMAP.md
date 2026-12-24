# TamuMux Roadmap

This roadmap tracks upcoming product milestones, distribution improvements, and verified bug fixes (cross-referenced with [`BUG_TRACKER.md`](BUG_TRACKER.md)).

---

## Milestone 1 — Seamless Local UX & One-Click Clients *(Current / v2.2.4)*

- [x] **Zero console window flashing on Windows**: `CREATE_NO_WINDOW` (without conflicting `DETACHED_PROCESS`) across daemon, integration probes, and updater; cached OpenCode detection; trimmed SSE integration polling; hidden installer init.
- [x] **Automatic reference model pricing**: Built-in 55-model pricing catalog (`internal/accounting/catalog.go`) with TAMU prefix/version normalization so spend tracking works out of the box while letting manual overrides and balance reconciliation take precedence.
- [x] **True one-click setup across all 6 native clients**:
  - Codex CLI (`experimental_bearer_token` + Responses-capable default model selection)
  - Claude Code (`ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`, and `modelPicker` in `~/.claude/settings.json`)
  - OpenCode (`service.json` + standalone `auth.json` + Windows user env + V2 plugin hooks & port propagation: `BUG-002`, `BUG-004`, `BUG-005`, `BUG-014`)
  - Continue (auto-managed `~/.continue/.env`)
  - Aider (`openai-api-key` in `~/.aider.conf.yml`)
  - Zed (`128000` context window, `tools` capability, Windows `TAMUMUX_API_KEY` user env)
  - Reliable Wails host clipboard copy across Overview & Connections (`BUG-008`)
- [x] **Gateway Anthropic & OpenAI streaming resilience**:
  - Sequential Anthropic SSE framing for parallel tool calls (`BUG-016`)
  - Array `content` / object `arguments` handling without false 502s (`BUG-018`, `BUG-020`)
  - Clean stream completion on EOF when upstream omits `[DONE]` (`BUG-019`)
  - Explicit handling of unsupported Anthropic content blocks such as PDF `document` blocks (`BUG-021`)
  - `OPTIONS` CORS preflight + `POST /v1/messages/count_tokens` for Claude Code (`BUG-023`)

---

## Milestone 2 — Bulletproof Updates, Autostart & Settings Consistency *(Completed)*

- [x] **Fix self-updater apply & rollback lifecycle** (`BUG-001`, `BUG-003`):
  - Shut down `tamumuxd` cleanly after spawning `tamumux-updater --apply-plan`, configure `RestartCmd` and `HealthCheckCmd`, resume router on pre-exit failure, and return an in-progress status instead of premature success.
  - Use the same stop → wait → restore → restart → health-check lifecycle for `--rollback` so SQLite and locked Windows `.exe` files are never modified live.
- [x] **Live settings vs. restart semantics** (`BUG-017`):
  - Rebind inference listener & refresh gateway snapshot when `inference_port` / `allowed_origins` change (binding the new listener first and returning 409 without saving if unavailable).
- [x] **Cross-platform autostart parity** (`BUG-006`, `BUG-007`):
  - Linux: run `systemctl --user daemon-reload && enable --now` (and `disable --now`), surfacing errors to the UI.
  - Windows: unify Inno Setup and in-app HKCU Run value name (`TamuMuxDaemon`) and clean up legacy `TamuMux` entry on install/disable/uninstall.
- [x] **Desktop UI reliability fixes** (`BUG-009`, `BUG-010`, `BUG-011`, `BUG-012`):
  - Confirm dialog on native menu **Stop Service…**
  - Controlled inputs on **Routing & Limits** so CLI/TUI edits never get overwritten on blur
  - Surface clipboard copy failures on **Rotate Local Key** and diagnostic messages on **Check for Updates**
- [x] **Long-lived Codex session pins** (`BUG-022`):
  - Tie `PruneSessionPins` retention to `max(7, log_retention_days)` and refresh `created_at` on use.

---

## Milestone 3 — Updates, Experimental Pooling & Frictionless Distribution *(v2.3.x / v2.4.0)*

- [x] **Auto-check for updates on launch (GUI & TUI)**: Perform a non-blocking check against the signed `release-manifest.json` when the Desktop GUI or interactive TUI starts (respecting `auto_check_updates` and update channel, and skipping `dev` builds).
- [x] **Update directly from GUI & TUI prompts**: When a newer version is detected on launch, surface an unobtrusive banner/status indicator in both the Desktop GUI and TUI allowing users to trigger `ApplyUpdate` (backup, verify signature, replace `tamumuxd` / `tamumux` / `tamumux-desktop` / `tamumux-updater`, and restart) directly without navigating to Activity or running the CLI.
- [x] **Experimental multi-account / multi-key pooling flag**: Opt-in `experimental_multi_account_pool` routing flag (with an explicit TAMU acceptable-use policy warning when enabled) allowing simultaneous routing, load balancing, and automatic failover across multiple TAMU accounts/keys and owners across GUI, TUI, and CLI.
- [x] **Automated Homebrew Cask sync**: Auto-update `Casks/tamumux.rb` on `master` during every tagged GitHub Release so `brew install --cask jeelo-byte/tamumux/tamumux` (and `brew upgrade`) stays current automatically.
- [ ] **Official WinGet catalog submission**: Submit `Jeelo-byte.TamuMux` manifests to `microsoft/winget-pkgs` and automate PR updates on release so Windows users can run a plain `winget install Jeelo-byte.TamuMux` with zero local-manifest flags.
- [ ] **Dedicated Homebrew tap (`Jeelo-byte/homebrew-tap`)**: Optionally mirror `Casks/tamumux.rb` to a standalone tap repo for shorter `brew install --cask jeelo-byte/tap/tamumux` syntax.
- [x] **Linux `.deb` dependency polish** (`BUG-015`): Declare `libgtk-3-0` & `libwebkit2gtk-4.1-0 | libwebkit2gtk-4.0-37` runtime dependencies when `tamumux-desktop` is bundled.
- [ ] **Linux APT repository**: Evaluate hosting a lightweight GitHub Pages APT repository / install script for one-line `apt` updates on Ubuntu/Debian.
- [x] **Windows portable console ergonomics** (`BUG-013`): Keep GUI-subsystem `tamumuxd.exe` for Inno Setup / login autostart while preserving console output in the portable ZIP.
- [ ] **Code signing & notarization**:
  - Windows Authenticode signing to remove SmartScreen warnings.
  - macOS Developer ID signing + Apple notarization to eliminate the first-launch `xattr -dr com.apple.quarantine` step.
