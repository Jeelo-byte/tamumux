# TamuMux Keyboard Reference

Both the interactive Bubble Tea TUI (`tamumux`) and the native Wails v2 Desktop GUI (`tamumux-desktop`) support complete keyboard-first navigation.

## Interactive TUI (`tamumux`)

Works cleanly in an **80×24** terminal and with monochrome / `NO_COLOR=1` terminals using explicit text badges (`[ACTIVE]`, `[COOLDOWN]`, `[INVALID]`, `[EXHAUSTED]`, `[WARN]`).

### Global Navigation

| Key | Action |
|---|---|
| `Tab` / `Shift+Tab` | Cycle forward / backward through the 7 views (`Overview`, `Keys`, `Models`, `Usage`, `Events`, `Integrations`, `Updates`) |
| `1` – `7` | Jump directly to a view |
| `↑` / `↓` or `k` / `j` | Move selection up / down (or scroll inside detail view) |
| `Enter` | Open detail / run primary action / confirm dialog |
| `Esc` | Close modal/detail, clear search filter, or cancel form |
| `/` | Focus search / filter input |
| `F5` | Refresh active view immediately |
| `?` | Toggle contextual help overlay |
| `q` / `Ctrl+C` | Quit TUI (leaves background `tamumuxd` running) |
| `s` / `Enter` *(when offline)* | Start the local `tamumuxd` background service |

### View-Specific Actions

| View | Keys |
|---|---|
| **1 · Overview** | `Enter` open account/bucket detail · `a` quick-add API key · `m` refresh models · `o` one-click OpenCode setup · `b` manual balance snapshot · `l` show local key (with confirmation) · `r` rotate local key (with confirmation) · `s` stop background service (with confirmation) |
| **2 · Keys** | `a` quick-add API key (masked input) · `n` add account · `t` test selected key/account via `/openai/models` · `T` test all enabled keys · `x` replace key secret · `e` edit account or key priority · `p` pause/enable account or key · `d` remove locally (with confirmation) · `l` show local key · `r` rotate local key |
| **3 · Models** | `r` refresh models from upstream · `Enter` run dry-run route simulation · `p` set model price (microUSD/MTok) · `s` change routing strategy |
| **4 · Usage** | `t` today · `m` this month · `d` last 30 days · `b` / `Enter` record manual balance snapshot |
| **5 · Events** | `Enter` inspect full redacted event details · `/` filter events |
| **6 · Integrations** | `i` one-click setup · `p` preview redacted config diff · `v` / `Enter` verify & inspect config/snippet · `c` custom model setup · `d` disconnect (with confirmation) |
| **7 · Updates** | `c` / `Enter` check for signed updates · `a` apply verified update · `b` roll back to previous backup |

### Form & Dialog Controls

| Key | Action |
|---|---|
| `Tab` | Move to next form field |
| `Ctrl+U` | Clear current form field |
| `Enter` / `y` | Submit form or confirm dialog |
| `Esc` / `n` | Cancel form or dialog |

---

## Desktop GUI (`tamumux-desktop`)

| Shortcut | Action |
|---|---|
| `1` – `6` | Switch between Overview, Accounts & Keys, Routing & Limits, Usage, Connections, Activity & Settings |
| `/` | Focus current view search input |
| `?` | Open Keyboard Shortcuts overlay |
| `r` | Refresh current view from `tamumuxd` |
| `Esc` | Close active modal/confirmation dialog or clear & blur search |
| `Tab` / `Shift+Tab` | Standard accessible focus navigation with visible focus rings |
| `Ctrl+Q` / `Cmd+Q` | Quit Desktop window (keeps `tamumuxd` running in background) |
| Menu → Service → Start / Stop | Start or cleanly drain & stop the background gateway |
| Menu → Service → Copy Endpoint URL | Copy `http://127.0.0.1:<port>/v1` (or Anthropic URL) to clipboard |
