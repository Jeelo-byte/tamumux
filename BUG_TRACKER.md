# TamuMux Bug Tracker

Verified bugs discovered during read-only codebase and live-gateway audits (2026-12-23).
Items tied to active integration or gateway work are routed directly to the active implementation agents; remaining items are tracked below for follow-up releases.

## Status Legend
- **Assigned (In Progress)**: Routed to an active agent in the current session.
- **Open**: Verified and triaged for upcoming milestones in [`ROADMAP.md`](ROADMAP.md).
- **Fixed**: Resolved and verified by automated tests.

---

## P0 — Breaks Core Flows

| ID | Status | Area | Summary | Primary Files |
|---|---|---|---|---|
| **BUG-001** | Fixed | Updater / Daemon | Auto-update reports `"update applied"`, drains the router, spawns `tamumux-updater --apply-plan`, and never exits `tamumuxd`; the helper times out after 60s, binaries are never swapped, and the daemon stays stuck draining. Missing `RestartCmd` and `HealthCheckCmd`. | `cmd/tamumuxd/daemon.go:200-209`, `cmd/tamumuxd/control.go:812-826`, `internal/updater/updater.go:312-380`, `internal/updater/apply.go:16-18` |
| **BUG-002** | Fixed | OpenCode Plugin | OpenCode v2 plugin (`setup(ctx)`) returns a V1 hook map (`command.execute.before`, `tool.execute.before`) instead of registering V2 hooks (`ctx.tool.hook("execute.before", ...)`), so the read-only shell guardrail never attaches on OpenCode 2.6+. | `plugins/opencode-tamumux/src/index.ts:205-249`, `internal/integrations/demo.go:57-61` |
| **BUG-003** | Fixed | Updater / Rollback | Rollback restores `tamumux.db`, config, and binaries while `tamumuxd` (and SQLite) are still live; `--rollback` never waits for `ParentPID` or restarts the daemon, failing on locked Windows `.exe` files and risking SQLite corruption. | `cmd/tamumuxd/control.go:829-841`, `internal/updater/updater.go:400-444`, `internal/updater/snapshot.go:113-150`, `cmd/tamumux-updater/main.go:193-226` |

---

## P1 — Wrong Results, Failed Setup, or Security / UX Traps

| ID | Status | Area | Summary | Primary Files |
|---|---|---|---|---|
| **BUG-004** | Fixed | OpenCode Plugin | Plugin `/healthz` check defaults to hardcoded `http://127.0.0.1:4000` and install never passes `TAMUMUX_GATEWAY_ORIGIN`, so non-4000 inference ports always show offline in plugin startup logs. | `plugins/opencode-tamumux/src/index.ts:37-39`, `internal/integrations/opencode.go:113-118`, `internal/integrations/edit.go` |
| **BUG-005** | Fixed | Linux AppImage / OpenCode | AppImage places the bundled plugin under `$APPDIR/usr/share/tamumux/plugins/opencode-tamumux`, but `findPluginCandidates` only checks beside `usr/bin` and `/usr/share/...`, causing OpenCode install to fail inside AppImage. | `internal/integrations/edit.go:343-357`, `packaging/linux/build-linux.sh:167-168` |
| **BUG-006** | Fixed | Linux Autostart | "Start at login" on Linux writes `~/.config/systemd/user/tamumuxd.service` without running `systemctl --user daemon-reload` / `enable --now`, and `control.go` discards autostart errors (`_ = d.applyAutostart(...)`). | `internal/autostart/autostart_linux.go:30-57`, `cmd/tamumuxd/control.go:88-89` |
| **BUG-007** | Fixed | Windows Autostart | Inno Setup writes HKCU Run value `TamuMux` while in-app settings writes `TamuMuxDaemon`. Disabling "Start at login" in the GUI leaves the installer Run entry active; enabling both launches two daemons. | `packaging/windows/tamumux.iss:75`, `internal/autostart/autostart_windows.go:15-19,47` |
| **BUG-008** | Fixed | Desktop GUI / Clipboard | `Copy Anthropic URL` and `Connections.tsx` copy actions call browser `navigator.clipboard`, which often fails in Wails webviews, even though the Go host already exposes `ClipboardSetText` / `CopyAnthropicURL`. | `desktop/frontend/src/views/Overview.tsx:359-365`, `desktop/frontend/src/views/Connections.tsx:85-91`, `desktop/app.go:521-555` |
| **BUG-009** | Fixed | Desktop GUI / Menu | Native menu **Service → Stop Service…** stops `tamumuxd` immediately without confirmation, unlike Overview's **Stop service** button. | `desktop/menu.go:60`, `desktop/frontend/src/App.tsx:214-219` |
| **BUG-010** | Fixed | Desktop GUI / Routing | Routing view uses uncontrolled `defaultValue` inputs that save on blur; live SSE updates from CLI/TUI changes do not update displayed values and a subsequent blur overwrites them with stale numbers. | `desktop/frontend/src/views/Routing.tsx:169-190,211-218` |
| **BUG-016** | Fixed | Gateway / Anthropic SSE | Parallel `tool_calls` streaming on `/v1/messages` closes block 0 when tool index 1 starts, then emits `content_block_delta` on already-closed block 0—producing invalid Anthropic SSE rejected by Claude Code. | `internal/gateway/anthropic.go:637-680,733-747` |
| **BUG-017** | Fixed | Daemon / Settings | `PUT /control/v1/settings` saves `inference_port` / `allowed_origins` to disk without rebinding the live gateway listener or updating its snapshot; integration installs read the saved port from disk and point IDEs at an unlistened port until restart. | `cmd/tamumuxd/control.go:56-92`, `cmd/tamumuxd/daemon.go:141-157`, `internal/gateway/server.go:68-91`, `internal/integrations/edit.go:187` |

---

## P2 — Narrower Functional / Compatibility Bugs

| ID | Status | Area | Summary | Primary Files |
|---|---|---|---|---|
| **BUG-011** | Fixed | Desktop GUI / Keys | `RotateLocalKey` ignores `ClipboardSetText` errors (`Copied=false, err=nil`), while Accounts UI unconditionally toasts "rotated and copied". | `desktop/app.go:514-518`, `desktop/frontend/src/views/Accounts.tsx:701-703` |
| **BUG-012** | Fixed | Desktop GUI / Updates | Menu **Check for Updates** toasts "You are up to date" even when `Check` returns a `diagnostic` (e.g., trust/repo unconfigured). | `desktop/frontend/src/App.tsx:233-235`, `internal/updater/updater.go:171-179` |
| **BUG-013** | Fixed | Windows Packaging | Building portable `tamumuxd.exe` with `-H=windowsgui` suppresses console output for `tamumuxd -version` / debugging in interactive PowerShell; consider GUI subsystem for Inno install only or attaching to parent console on TTY. | `packaging/scripts/build-windows.ps1:72`, `cmd/tamumuxd/main.go:27-46` |
| **BUG-014** | Fixed | OpenCode Plugin | Read-only shell command filter tokenizer rejects parentheses in Windows paths (`C:\Program Files (x86)\...`) and `TAMUMUX_EXECUTABLE` omits `.cmd`/`.bat`/`.ps1` wrappers while the reference regex matches them. | `plugins/opencode-tamumux/src/index.ts:148-181` |
| **BUG-015** | Fixed | Linux `.deb` Packaging | Debian package includes `tamumux-desktop` when built with WebKit headers, but `Depends:` lists only `libc6`, causing GUI startup failures on machines missing `libwebkit2gtk-4.1-0`. | `packaging/linux/build-linux.sh:99-127` |
| **BUG-018** | Fixed | Gateway / JSON Parsing | `sseObserver.nonStream` decodes chat `message.content` and tool `arguments` strictly as `string`, causing valid array content or object arguments from upstream to return `502 upstream_interrupted`. | `internal/gateway/stream.go:29-36,178-203`, `internal/gateway/generate.go:283-289` |
| **BUG-019** | Fixed | Gateway / Streaming EOF | Anthropic `/v1/messages` and OpenAI `/v1/chat/completions` streams abort without `message_stop` on clean EOF if the upstream omits a final `[DONE]` line even after `finish_reason=stop`. | `internal/gateway/anthropic.go:813-830`, `internal/gateway/stream.go:125-128,244-258` |
| **BUG-020** | Fixed | Gateway / Anthropic SSE | Streaming `delta.content` is typed as `string`; upstream array content deltas fail unmarshaling and are silently dropped, returning an empty successful message. | `internal/gateway/anthropic.go:693-721,765-768` |
| **BUG-021** | Fixed | Gateway / Anthropic Input | Unsupported Anthropic content block types (e.g., base64 PDF `document` blocks from Claude Code) are silently skipped, sending an empty `{"role":"user","content":""}` turn and returning HTTP 200. | `internal/gateway/anthropic.go:258-281` |

---

## P3 — Protocol Polish & Long-Running Sessions

| ID | Status | Area | Summary | Primary Files |
|---|---|---|---|---|
| **BUG-022** | Fixed | Daemon / Codex Sessions | Hourly retention hard-codes a 7-day cutoff for `PruneSessionPins` (ignoring `log_retention_days` and not refreshing on use), causing multi-day Codex `/v1/responses` continuations to return `400 unknown_previous_response`. | `cmd/tamumuxd/daemon.go:299`, `internal/store/ledger.go:421-429`, `internal/gateway/generate.go:127-132` |
| **BUG-023** | Fixed | Gateway / CORS & Claude Code | `OPTIONS` preflight requests return 404 even for allowed origins, and Claude Code's `POST /v1/messages/count_tokens` returns 404. | `internal/gateway/server.go:225-232` |

---

## Recently Fixed (Current Session)

| ID | Status | Area | Summary |
|---|---|---|---|
| **FIX-001** | Fixed | Windows UX | Eliminated flashing Command Prompt windows on every prompt (`CREATE_NO_WINDOW` without `DETACHED_PROCESS` in `internal/integrations/exec_windows.go`, `internal/ipc/detach_windows.go`, `internal/updater/*`; 60s OpenCode probe cache; skip `ListIntegrations` on routine SSE events; silent `tamumux.exe init` in Inno Setup). |
| **FIX-002** | Fixed | Accounting / Pricing | Added built-in 55-model reference pricing catalog (`internal/accounting/catalog.go`) with TAMU prefix/version normalization so USD spend estimates work automatically while preserving user overrides and `CostUnknown` for unrecognized models. |
| **FIX-003** | Fixed | One-Click IDE Setup | Automatic local bearer key sync and config fixes across all 6 native integrations (Codex `experimental_bearer_token` + Responses model selection, Claude Code `ANTHROPIC_AUTH_TOKEN`, OpenCode `auth.json` + `service.json`, Continue `.env`, Aider `openai-api-key`, Zed `128000` context + `tools` + Windows `HKCU\Environment`). |
