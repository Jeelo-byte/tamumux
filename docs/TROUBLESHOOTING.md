# TamuMux Troubleshooting & Recovery

## 1. Port Collision (`127.0.0.1:4000` Already in Use)
- **Symptom**: `tamumuxd` reports address already in use on `127.0.0.1:4000`.
- **Recovery**:
  1. Check what is using port 4000 (`netstat -ano | findstr :4000` on Windows, `lsof -i :4000` on macOS/Linux).
  2. Either stop the conflicting process or change `inference_port` in **Activity & Settings** (or `config.json`) and restart `tamumuxd` (`tamumux stop && tamumux start`).
  3. Re-run `tamumux opencode install` (or update your IDE's base URL) to match the new port.

## 2. Daemon Unreachable (`Exit Code 3`)
- Run `tamumux doctor` to inspect IPC socket/pipe permissions, vault availability, and database health.
- Run `tamumux start` to launch `tamumuxd` manually.
- On Linux/macOS, confirm your state directory has mode `0700` and no stale permissions block `control.sock`.

## 3. Secrets & OS Vault Issues
- TamuMux NEVER stores upstream keys or the local bearer key in SQLite, `config.json`, logs, or exports.
- **Windows**: Uses Windows Credential Manager (`advapi32.dll`).
- **macOS**: Uses macOS Keychain (`security -i` over stdin so keys never appear in `ps`/argv).
- **Linux**: Uses Secret Service (`secret-tool` over D-Bus) when available, automatically falling back to an authenticated AES-256-GCM encrypted file vault (`vault.enc` + `0600` key) on headless servers and WSL.
- To force the encrypted local vault in headless/CI environments: set `TAMUMUX_VAULT=file`.
- Removing a key in TamuMux removes ONLY the local vault entry; revoke compromised keys directly on `https://chat.tamu.ai`.

## 4. Budget Projections, Unknown Costs & Reset Clocks
- **Missing model prices**: TamuMux never assumes `$0`/free when a model has no configured rate — it marks those requests as `unknown` cost. Set model rates in **Routing & Limits** or `tamumux models price-set`.
- **Clock conflict (`America/Chicago` vs UTC)**: TamuMux defaults to `00:00 America/Chicago` (per the TAMU Daily Usage Allowance page and December notice), using embedded `time/tzdata` to handle 23-hour spring-forward and 25-hour fall-back DST days. You can override the reset timezone per bucket if needed.
- **Reconciling with Your AI Usage**: Open `https://chat.tamu.ai`, click the dollar icon under any response, and record the official remaining balance in **Usage -> Reconcile** or `tamumux limits snapshot`. Subsequent local spend is subtracted from that snapshot; a newer snapshot supersedes the baseline cleanly without double-debiting.
- **429 vs Daily Exhaustion**: An ambiguous `429` triggers `Retry-After` or bounded exponential backoff and pauses sibling keys on the same bucket so fair-use throttling is respected — it does NOT mark the entire day exhausted. Only explicit daily quota exhaustion disables the affected bucket until reset.

## 5. Cursor & Remote-Proxy Clients
- Cursor custom-provider traffic can route through Cursor's remote proxy servers, which cannot reach `127.0.0.1` on your machine.
- TamuMux intentionally binds ONLY to `127.0.0.1` and does NOT open LAN listeners or public tunnels. Use OpenCode, Claude Code, Codex CLI, Zed, Aider, Roo Code / Kilo Code, Continue, Cline, or any local OpenAI- (`http://127.0.0.1:4000/v1`) or Anthropic-compatible (`http://127.0.0.1:4000/v1/messages`) client that connects directly to loopback.

## 6. OpenCode Integration Recovery
- TamuMux always creates a timestamped backup next to `opencode.jsonc` before editing and preserves JSONC comments and unrelated providers.
- Run `tamumux opencode status` to inspect configuration and plugin state, `tamumux opencode install` to repair idempotently, or `tamumux opencode remove` to cleanly remove only TamuMux-owned entries.

## 7. Failed Updates & Rollback

Run `tamumux update check` to see the current service version and any previous installation error. If the service is offline, choose **Start Service** or run `tamumux start`. The desktop app can show the previous error even while the service is stopped.

When an automatic install cannot finish, TamuMux tries to show the verified download in Finder, File Explorer or the Linux file manager. If no file manager is available, follow the path and instructions in the error. An unverified download is never offered for manual installation.

- **macOS direct install**. Choose **File > Stop Service & Quit**. Open the DMG, drag TamuMux to Applications, choose **Replace**, then reopen TamuMux and start the service if needed. If an older version reports `native package cannot be applied by binary swap`, use **Shift+Command+G** in Finder and enter `~/Library/Application Support/TamuMux/updates/staging/`. Open the version folder for the verified DMG. Older releases need a one-time manual upgrade to a build containing the new updater.
- **macOS trust**. The release workflow ad-hoc signs the app. The DMG has no Apple Developer ID signature or notarization. TamuMux verifies the publisher's Ed25519 signature on the release manifest, checks the DMG size and SHA-256 and verifies the app's code signature before replacing the bundle. Allow any macOS approval prompt you trust. For a verified manual download blocked by Gatekeeper, use **System Settings > Privacy & Security > Open Anyway**.
- **Windows**. Close any other open TamuMux sessions before running the verified Setup file. If using the portable ZIP, stop the service and extract into the same folder.
- **Linux**. Approve the system prompt for the Debian package. On a headless system, run the displayed `sudo apt install` command with the verified local file. For an AppImage, make the download executable and replace the original file at the same path.
- **Package managers**. Homebrew and WinGet upgrades may lag the release. Retry with `brew upgrade --cask tamumux` or `winget upgrade Jeelo-byte.TamuMux` when available. Restart TamuMux afterwards.

Direct macOS bundle, AppImage and portable updates restore the previous installation and data snapshot if the new service fails its health check. If rollback is available, use `tamumux update rollback --confirm-data-loss` only after accepting that newer records can be lost. Installer-managed installations require their own recovery tools. Development builds without a pinned update key cannot install signed updates.
