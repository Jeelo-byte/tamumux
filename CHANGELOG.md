# Changelog

All notable changes to TamuMux are documented in this file.

## [2.3.2] - 2026-12-24

### Added
- **Groups / Pools with Isolated Local API Keys & Per-Key Dual Buckets (SQLite v4)**: Restructured accounts & keys around Groups / Pools (`Default` plus user-created groups). Each group has its own local bearer API key (`tmx_local_...`) that strictly scopes `/v1/models` and inference routing to that group's TAMU keys, and each TAMU API key is stored once with its own dedicated **$20/day Commercial Cloud** and **$100/day TAMUS Hosted** budgets. Legacy split Commercial/Hosted accounts are automatically merged on upgrade while preserving historical attempts and snapshots.
- **Active-Key Mode & Per-Group Experimental Pooling Failover**: In normal mode, each group routes through its selected active TAMU key. When Experimental Pooling is enabled, TamuMux automatically routes and fails over across enabled keys within the authenticated group on HTTP `429` rate limits, cooldowns, daily quota/budget limits, invalid keys, and pre-stream upstream `5xx` API errors.
- **Full Group Management Parity Across GUI, TUI & CLI**: Added `tamumux groups` (`list`, `add`, `rename`, `remove`, `add-key`, `set-active`, `local-key`, `rotate-key`, `limits`), interactive TUI group & pool management shortcuts (`g`, `a`, `A`, `L`, `l`, `r`, `e`, `d`, `P`), and Desktop GUI group cards with per-group local key controls, independent limits editor, **Global Pool Breakdown** on Overview, per-key status badges (`Active`/`Ready`, `Rate limited`, `Cooldown`, `Limit reached`, `Invalid`, `Paused`), and single-row icon action buttons with hover tooltips.

### Fixed
- **Strict Model-to-Bucket Classification & Accounting**: Added `ClassifyModelBucket` so Commercial Cloud models (e.g. `claude-opus-5-5`, GPT/o-series, Gemini) always route and bill exclusively to `commercial_cloud`, while TAMU-hosted open-source models (`meta-models/Muse-Glimmer-30B`, `mistralai/Mistral-Medium-3.5-128B`, `nvidia/NVIDIA-Nemotron-3-Super-120B-A12B`, `ornith-ai/Ornith-1.5-397B`, `poolside/Laguna-S-2.1`, `TAMU: Study Mode`, Gemma, Llama, DeepSeek, Qwen, gpt-oss) always route and bill exclusively to `tamus_hosted`.

## [2.3.1] - 2026-12-24

### Added
- **Streaming `include_usage` Auto-Injection (`/v1/chat/completions`)**: Automatically injects `stream_options: {"include_usage": true}` on streaming chat completion requests when clients omit `stream_options` (preserving explicit client settings and `/v1/responses`), and enables `includeUsage: true` in generated OpenCode provider configs so upstream providers emit measured token & cache usage.
- **OpenCode Auto-Adopt & `--adopt` Repair Flow**: Automatically adopts unmodified stale TamuMux-generated loopback provider blocks in `opencode.jsonc` (such as after a profile reset) while keeping customized providers protected unless `--adopt` is explicitly passed (`tamumux opencode install --adopt` / `tamumux connect opencode --adopt`).
- **Long-Context Tiered Pricing (SQLite v3)**: Added optional long-context threshold and tiered input/cached/output rates (`long_context_threshold_tokens`, `long_input_microusd_per_mtok`, `long_output_microusd_per_mtok`, `long_cached_input_microusd_per_mtok`) with automatic `v1/v2 → v3` migration, verified `>100k`/`>272k` tiers across 14 models in `pricing.json` + `site/pricing.json`, automatic tier selection in `ComputeCost` and `ComputeCacheSavings`, and optional long-context rate editing + tier badges in the Desktop Usage pricing UI.
- **TUI & macOS Menu Bar / Atoll Cache Parity**: Added today's cache hit % and estimated cache savings to the TUI Overview, Usage header/model rows, macOS menu bar, and Atoll Dynamic Island summary, plus a `y` hotkey in the TUI Models view to sync online reference prices.
- **Online Pricing Catalog URL Setting**: Added an **Online pricing catalog URL** field in Desktop Activity & Settings (`pricing_catalog_url`, blank for default GitHub Pages feed or `disabled` for offline built-in catalog only).

## [2.3.0] - 2026-12-24

### Added
- **Live Online + Embedded 97-Model Reference Pricing Catalog**: Expanded the built-in pricing catalog (`internal/accounting/pricing.json`) to cover the live Texas A&M (`chat-api.tamu.ai`) model catalog (Claude 4.5–5.6, GPT-4.1/5.x/6.x, Gemini 2.5–4.x, and open-weights/TAMUS-hosted reference rates) alongside legacy families, mirrored to GitHub Pages (`site/pricing.json` → `https://jeelo-byte.github.io/tamumux/pricing.json`).
- **Two-Copy Online Pricing Sync & Custom Override Precedence**: Added SQLite schema v2 (`catalog_prices` and `catalog_meta` tables with automatic `v1 → v2` migration), serialized ETag-aware background and on-demand sync (`POST /control/v1/prices/sync`, `GET /control/v1/prices/catalog`, CLI `tamumux models price-list|price-sync|price-reset`), and strict 3-tier precedence (**User custom overrides → Synced online catalog → Embedded built-in catalog**).
- **Token & Prompt-Cache Breakdown + Estimated Cache Savings**: Added per-attempt `cache_savings` accounting (`ComputeCacheSavings`) with automatic historical backfill, uncached input (`input - cached`), processed tokens (`input + output`), cache hit %, and estimated USD savings across SQLite, Usage reports, CSV/JSON exports, CLI `tamumux usage show`, Overview today metrics, and a live SSE-refreshed **Token & cache breakdown** card with stacked bar and breakdown columns in the Desktop Usage view.
- **Desktop Model Pricing Editor**: Added a searchable **Model pricing & online catalog** section in the Usage view with live sync status, one-click **Sync online prices**, USD/1M token rate editing, and custom override **Reset** back to catalog defaults.
- **Anthropic-Style Usage Fallback**: Added `cache_read_input_tokens` fallback parsing in `internal/gateway/stream.go` alongside OpenAI `prompt_tokens_details.cached_tokens` / `input_tokens_details.cached_tokens`.

## [2.2.4] - 2026-12-24

### Fixed
- A single confirmed update now installs the service, CLI/TUI, updater, desktop app and bundled OpenCode plugin together. The desktop app reopens after updates started there.
- Direct macOS installs now replace the complete app from a verified DMG. Windows Setup, portable archives, AppImage and managed installations use their own update paths.
- If automatic installation fails, TamuMux tries to show the verified download in the system file manager and displays recovery steps. Updates allow more time for slow downloads and check the restarted service version.

### Upgrading from an older release
- If the old updater stops after downloading a DMG, choose **File > Stop Service & Quit**, open the v2.2.4 DMG, drag TamuMux into Applications and choose **Replace**. Reopen the app and start the service if needed. Homebrew users can run `brew upgrade --cask tamumux`.

## [2.2.3] - 2026-12-23

### Fixed
- Claude Code setup now lists discovered chat models in `/model` on v2.1.242 and later. Rerun setup to refresh the list.
- The prices view discovers models on first use. At startup, the daemon estimates missing costs for completed requests using applicable saved rates or built-in reference prices. This can increase reported spend and trigger an enabled budget cap. Existing costs stay unchanged.
- Unlisted GPT-5 and Claude variants no longer inherit a shorter model name's rate.

## [2.2.2] - 2026-12-23

### Added
- **Auto-Check for Updates on Launch & Direct Update Prompts (GUI & TUI)**: Non-blocking startup checks against signed `release-manifest.json` (respecting `auto_check_updates` and skipping `dev` builds) with a top banner in Desktop GUI (**Update now** / **Release notes** / **Dismiss**) and a global `[UPDATE vX.Y.Z · U apply]` prompt in TUI.
- **Opt-In Experimental Multi-Account / Multi-Key Pooling (`experimental_multi_account_pool`)**: Adds an explicit experimental flag (with a Texas A&M acceptable-use policy disclaimer/confirmation across Desktop GUI, TUI, and CLI) enabling simultaneous routing, load balancing, model discovery, and automatic failover across multiple TAMU accounts/keys and owners on `daily_quota_exhausted` and HTTP `429`, plus `tamumux owners list/add` and a one-click pooled-account preset in Quick Add API Key.
- **Automated Homebrew Cask Sync**: Automatically updates `Casks/tamumux.rb` on `master` during every tagged release.
- **Automatic Reference Model Pricing Catalog**: Built-in 55-model reference pricing catalog (`internal/accounting/catalog.go`) covering OpenAI, Anthropic, Google Gemini, and open-weights/TAMUS-hosted model families with TAMU prefix and version normalization (`protected.*`, `tamus.*`, dated tags). Enables automatic per-request USD spend estimation out of the box while keeping manual price overrides authoritative and unrecognized models honestly marked `unknown`.
- **Copy-Paste Install Commands & Homebrew Tap**: Added copy-paste WinGet, PowerShell, Homebrew (`Casks/tamumux.rb`), Debian/Ubuntu `apt`, and AppImage install commands to the top of `README.md` and the landing page (`site/`).
- **Project Bug Tracker & Roadmap**: Added `BUG_TRACKER.md` and `ROADMAP.md` tracking verified audit items and distribution milestones.

### Fixed
- **Eliminated Flashing Windows Console Windows**: Fixed `CREATE_NO_WINDOW` (removing conflicting `DETACHED_PROCESS`) across `tamumuxd` launch, OpenCode detection probes, and updater commands; added a 60-second OpenCode probe cache; stopped polling `ListIntegrations()` on routine prompt SSE events; built the Inno Setup daemon with `-H=windowsgui` (while preserving console output in the portable ZIP); and hid post-install `tamumux.exe init`.
- **True One-Click Auth Sync for All 6 Native IDE Integrations**:
  - **Codex CLI**: Syncs `experimental_bearer_token` directly in `[model_providers.tamumux]` (omitting conflicting `env_key`) to eliminate `401 Unauthorized` errors, and selects a `SupportsResponses`-capable default model.
  - **Claude Code**: Syncs `env.ANTHROPIC_AUTH_TOKEN` alongside `env.ANTHROPIC_BASE_URL` in `~/.claude/settings.json` (`0600`, cleanly restored on Disconnect, redacted in diffs).
  - **OpenCode**: Imports and activates the local bearer key directly in OpenCode's standalone auth DB (`opencode auth import --standalone` + `auth switch`) alongside `auth.json`, `service.json`, and Windows `HKCU\Environment`—fixing standalone OpenCode and T3 Code + OpenCode `401` errors; ported `opencode-tamumux` to V2 plugin hooks, propagated live gateway port `TAMUMUX_GATEWAY_ORIGIN`, fixed Linux AppImage plugin discovery, and fixed Windows `(x86)` / `.cmd` read-only filter matching.
  - **Continue**: Automatically writes and cleans up `TAMUMUX_LOCAL_API_KEY` in `~/.continue/.env` (`0600`).
  - **Aider**: Writes `openai-api-key` in `~/.aider.conf.yml` (`0600`, cleanly restored on Disconnect).
  - **Zed**: Upgraded `available_models` to `max_tokens: 128000` with `capabilities.tools = true`, and synced `TAMUMUX_API_KEY` into Windows `HKCU\Environment`.
- **Gateway Anthropic & OpenAI Streaming Resilience**: Fixed sequential Anthropic SSE framing for parallel `tool_calls`, decoded array `content`/`delta.content` and object `arguments` without false 502s, handled clean EOF without `[DONE]` after `finish_reason`, rejected unsupported Anthropic block types (such as PDF `document`) with HTTP 400 instead of silently stripping them, and added `OPTIONS` CORS preflight plus Claude Code `POST /v1/messages/count_tokens`.
- **Self-Updater Apply & Rollback Lifecycle**: Configured `RestartCmd` and `HealthCheckCmd`, returned `RestartPending` and cleanly shut down `tamumuxd` after detached helper handoff for both apply and rollback so locked Windows binaries and SQLite are swapped/restored safely, and resumed the router on pre-handoff errors.
- **Live Settings, Autostart, Packaging & Desktop UI**: Rebound `inference_port` and updated `AllowedOrigins`/timeouts live on settings save; ran `systemctl --user daemon-reload && enable/disable --now` on Linux autostart and surfaced errors; unified Windows HKCU Run value to `TamuMuxDaemon`; added GTK/WebKit runtime dependencies to desktop `.deb` packages; switched Overview/Connections copy buttons to Wails host clipboard; added confirmation to native menu **Stop Service…**; made Routing inputs controlled and SSE-synced; surfaced clipboard failures on key rotation and diagnostics on update checks; and tied Codex session pin retention to `max(7, log_retention_days)` with touch-on-use.

## [2.2.1] - 2026-12-23

### Fixed
- Defaulted Quick Add API Key in Desktop GUI and TUI to configure both Commercial Cloud (`$20/day`) and TAMUS Hosted (`$100/day`) buckets automatically with one TAMU key, with clearer bucket model-filtering guidance.
- Improved cross-platform OpenCode, Claude Code, Codex, Zed, and Aider binary and config detection on Windows, macOS, and Linux.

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
