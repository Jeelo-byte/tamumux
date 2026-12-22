# TamuMux v2 Quick Start

## Option 1: Desktop GUI Setup (No Terminal Required)

1. Install TamuMux using the native package for your OS:
   - **Windows x64**: Run `TamuMux-Setup-<version>-windows-amd64.exe` (per-user install to `%LOCALAPPDATA%\Programs\TamuMux`, Start Menu shortcuts, optional user PATH and login startup).
   - **macOS arm64**: Open `TamuMux-<version>-macos-arm64.dmg` (drag `TamuMux.app` to Applications) or run `TamuMux-<version>-macos-arm64.pkg`.
   - **Linux x64**: Install `tamumux_<version>_amd64.deb` (`sudo apt install ./tamumux_*.deb`) or run the AppImage / CLI archive.
2. Launch **TamuMux** from Start Menu / Applications. It starts the shared `tamumuxd` background service on demand.
3. Open **Accounts & Keys** (`2`), add your authorized TAMU account (`https://chat-api.tamu.ai`, prefix `/openai`) and paste your personal API key (saved exclusively to your OS credential vault). Click **Test** to verify via `GET /openai/models`.
4. Open **Overview** (`1`) to copy the local URL (`http://127.0.0.1:4000/v1`) and local bearer key (separately, with confirmation warning).
5. Open **Connections** (`5`), select **OpenCode** (or Continue / Cline / Generic), click **Connect**, and click **Verify**.
6. Closing the desktop window leaves `tamumuxd` running cleanly in the background.

---

## Option 2: Complete Terminal-Only Setup (Headless / SSH / CLI)

You can install only the CLI/daemon archive (`tamumux`, `tamumuxd`, `tamumux-updater`) and configure everything from a terminal without a desktop environment:

```bash
# 1. Initialize profile and start the background daemon
tamumux init
tamumux start
tamumux status --json

# 2. Add your personal TAMU Commercial Cloud account
tamumux accounts add "TAMU Commercial" --bucket commercial_cloud

# 3. Add your API key securely via stdin (NEVER pass secrets as CLI flags)
printf '%s\n' "$YOUR_TAMU_KEY" | tamumux keys add <account-id> tamu-primary --key-stdin

# 4. Test the credential via GET /openai/models and refresh the model cache
tamumux keys test <credential-id>
tamumux models refresh

# 5. Optional: record a manual balance snapshot from Your AI Usage ($14.00 = 14000000 microUSD)
tamumux limits snapshot commercial_cloud 14000000 --note "Your AI Usage check"

# 6. Copy your stable local key (deliberate warning shown)
tamumux keys local-copy

# 7. Connect OpenCode (safe JSONC-preserving merge + read-only plugin)
tamumux opencode install
tamumux opencode status

# 8. Or open the interactive 7-view keyboard TUI at any time
tamumux
```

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

# Stream a chat completion
curl -sS -N "$OPENAI_BASE_URL/chat/completions" \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "protected.gpt-4.1",
    "stream": true,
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
