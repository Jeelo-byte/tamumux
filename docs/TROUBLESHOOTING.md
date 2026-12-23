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
- Development builds (`Channel=dev`) have no pinned Ed25519 public key and intentionally refuse `update apply` with a clear diagnostic.
- If an official signed upgrade fails health checks after swapping binaries, `tamumux-updater` automatically restores the previous verified binaries and SQLite/config snapshot.
- To roll back manually: run `tamumux update rollback` (add `--confirm-data-loss` if new usage records were written since the backup).
- If installed via `.deb`, Homebrew, or WinGet, TamuMux respects package-manager ownership and directs you to upgrade via `apt`, `brew upgrade --cask tamumux`, or `winget upgrade Jeelo-byte.TamuMux`.
