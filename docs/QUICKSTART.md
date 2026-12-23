# TamuMux v2 Quick Start

## Option 1: Desktop GUI Setup (No Terminal Required)

1. Install TamuMux using the native package for your OS:
   - **Windows x64**: Run `TamuMux-Setup-<version>-windows-amd64.exe` (per-user install to `%LOCALAPPDATA%\Programs\TamuMux`, Start Menu shortcuts, optional user PATH and login startup), extract the portable `.zip`, or use the generated WinGet manifests in `packaging/winget/` / release assets.
   - **macOS arm64**: Open `TamuMux-<version>-macos-arm64.dmg` (drag `TamuMux.app` to Applications), install via the generated Homebrew Cask (`tamumux.rb`), or run `TamuMux-<version>-macos-arm64.pkg`. For ad-hoc signed builds downloaded in a browser, run `xattr -dr com.apple.quarantine /Applications/TamuMux.app` once before opening.
   - **Linux x64**: Install `tamumux_<version>_amd64.deb` (`sudo apt install ./tamumux_*.deb`), execute `TamuMux-<version>-linux-amd64.AppImage` (`chmod +x`), or extract the headless CLI archive.
2. Launch **TamuMux** from Start Menu / Applications. It starts the shared `tamumuxd` background service on demand (and displays live usage & remaining budget in the macOS top menu bar; optionally enable **Atoll Dynamic Island Live Activity** under Settings if you run [Atoll](https://github.com/Ebullioscopic/Atoll)).
3. Open **Accounts & Keys** (`2`) and click **Add API Key**. A single TAMU API key unlocks both **Commercial Cloud** (`$20/day`) and **TAMUS Hosted** (`$100/day`) models — the default **Both TAMU buckets** preset sets up both accounts (`TAMU Commercial` and `TAMU Hosted`) with that same key (saved exclusively to your OS credential vault) so TamuMux can track and enforce the two daily budgets separately. Leave **Test key & refresh models** checked to verify via `GET /openai/models`.
4. Open **Overview** (`1`) to monitor live tokens, account-by-account usage & reset countdowns, and copy the OpenAI URL (`http://127.0.0.1:4000/v1`), Anthropic URL (`http://127.0.0.1:4000`), or local bearer key (with explicit confirmation).
5. Open **Connections** (`5`), choose **OpenCode**, **Claude Code**, **Codex CLI**, **Zed**, **Aider**, **Continue**, **Cline**, **Roo Code**, or **Generic**, preview the redacted diff, click **Setup**, and click **Verify**.
6. Closing the desktop window leaves `tamumuxd` running cleanly in the background.

---

## Option 2: Complete Terminal-Only Setup (Headless / SSH / CLI)

You can install only the CLI/daemon archive (`tamumux`, `tamumuxd`, `tamumux-updater`) and configure everything from a terminal without a desktop environment:

```bash
# 1. Initialize profile and start the background daemon
tamumux init
tamumux start
tamumux status --json

# 2. Add accounts for both TAMU daily budgets
#    One TAMU API key gives access to both Commercial Cloud ($20/day) and TAMUS Hosted ($100/day) models;
#    TamuMux creates one account per bucket so it can track and enforce each daily budget separately.
tamumux accounts add "TAMU Commercial" --bucket commercial_cloud --tools --responses --stream
tamumux accounts add "TAMU Hosted" --bucket tamus_hosted --tools --responses --stream

# 3. Save the SAME API key to both accounts securely via stdin (NEVER pass secrets as CLI flags)
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <commercial-account-id> tamu-commercial --key-stdin
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <hosted-account-id> tamu-hosted --key-stdin

# 4. Test the credential via GET /openai/models and refresh the model cache (discovers models in both budgets)
tamumux keys test <credential-id>
tamumux models refresh

# 5. Optional: record a manual balance snapshot from Your AI Usage ($14.00 = 14000000 microUSD)
tamumux limits snapshot commercial_cloud 14000000 --note "Your AI Usage check"

# 6. Copy your stable local key (deliberate warning shown)
tamumux keys local-copy

# 7. Connect your IDE / CLI (safe comment-preserving merges)
tamumux opencode install       # OpenCode + read-only plugin
tamumux connect claude-code    # Claude Code via Anthropic /v1/messages
tamumux connect codex          # Codex CLI via ~/.codex/config.toml
tamumux connect zed            # Zed via ~/.config/zed/settings.json
tamumux connect aider          # Aider via ~/.aider.conf.yml

# 8. Or open the interactive 7-view keyboard TUI (with live token dashboard) at any time
tamumux
```

Claude Code v2.1.242 or later lists discovered chat models in `/model`. Rerun `tamumux connect claude-code` after the model list changes, then restart Claude Code. Setup preserves a custom `modelPicker` and any existing gateway discovery preference.

### Scriptable Exit Codes

| Code | Meaning |
|---:|---|
| `0` | Success |
| `1` | General runtime error |
| `2` | Invalid arguments or rejected secret-in-argv |
| `3` | Background daemon unreachable |
| `4` | Auth or OS vault error |
| `5` | Routing or upstream failure |
| `6` | Update signature, trust, or rollback error |

---

## Generic OpenAI-Compatible Client Example

```bash
export OPENAI_BASE_URL="http://127.0.0.1:4000/v1"
export OPENAI_API_KEY="$(tamumux keys local-copy)"

# List cached/discovered models
curl -sS "$OPENAI_BASE_URL/models" \
  -H "Authorization: Bearer $OPENAI_API_KEY"

# Stream a chat completion (OpenAI-compatible)
curl -sS -N "$OPENAI_BASE_URL/chat/completions" \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "protected.gpt-4.1",
    "stream": true,
    "messages": [{"role": "user", "content": "Reply with one word: ready"}]
  }'
```

## Anthropic Messages API Example (Claude Code & Anthropic SDKs)

```bash
export ANTHROPIC_BASE_URL="http://127.0.0.1:4000"
export ANTHROPIC_AUTH_TOKEN="$(tamumux keys local-copy)"

curl -sS "$ANTHROPIC_BASE_URL/v1/messages" \
  -H "x-api-key: $ANTHROPIC_AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "claude-haiku-4-5",
    "max_tokens": 64,
    "messages": [{"role": "user", "content": "Reply with one word: ready"}]
  }'
```

---

## Offline Mock Demo (Zero TAMU Spend)

Run a complete local streaming + tool-call demo against the built-in mock TAMU upstream without touching your real IDE config or spending TAMU credits:

```bash
tamumux opencode demo --json
```

## Opt-In Live TAMU Smoke Test (Explicit User Authorization Only)

Only when you explicitly want to test a real personal TAMU API key (starting with read-only model discovery to avoid quota exhaustion):

```bash
# 1. Start isolated smoke profile
export TAMUMUX_PROFILE=live-smoke
tamumux start

# 2. Add your personal key via masked TTY prompt (no argv exposure)
tamumux keys add --account <account-id> --alias live-personal

# 3. Read-only model discovery check first (zero token spend)
tamumux keys test <credential-id>
tamumux models list --refresh --json

# 4. Single minimal chat completion (max_tokens=8)
curl -sS http://127.0.0.1:4000/v1/chat/completions \
  -H "Authorization: Bearer $(tamumux keys local-copy)" \
  -H "Content-Type: application/json" \
  -d '{"model":"<discovered-model-id>","max_tokens":8,"messages":[{"role":"user","content":"Say ok"}]}'
```
