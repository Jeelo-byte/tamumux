# TamuMux Keyboard Reference

Both the interactive Bubble Tea TUI (`tamumux`) and the native Wails v2 Desktop GUI (`tamumux-desktop`) support complete keyboard-first navigation.

## Interactive TUI (`tamumux`)

Works cleanly in an **80×24** terminal and with monochrome / `NO_COLOR=1` terminals using explicit text badges (`[ACTIVE]`, `[COOLDOWN]`, `[INVALID]`, `[EXHAUSTED]`, `[WARN]`).

| Key | Action |
|---|---|
| `Tab` / `Shift+Tab` | Cycle forward / backward through the 7 views (Overview, Keys, Models, Usage, Events, Integrations, Updates) |
| `1` – `7` | Jump directly to a view |
| `↑` / `↓` or `k` / `j` | Move selection up / down |
| `Enter` | Open detail / execute primary action / confirm dialog |
| `Esc` | Cancel modal, clear search filter, or return |
| `/` | Focus search / filter input |
| `?` | Toggle contextual help overlay |
| `r` | Refresh active view immediately |
| `a` | Add account / key (uses masked input for secrets) |
| `t` | Test selected credential via `/openai/models` |
| `e` / `p` | Enable / pause selected account or credential |
| `s` | Record manual balance snapshot (in Overview / Usage) |
| `d` | Remove selected account or credential (requires explicit confirmation; clarifies local removal vs upstream revocation) |
| `K` | Rotate local bearer key (requires explicit confirmation) |
| `q` / `Ctrl+C` | Quit TUI (leaves background `tamumuxd` running) |

## Desktop GUI (`tamumux-desktop`)

| Shortcut | Action |
|---|---|
| `1` – `6` | Switch between Overview, Accounts & Keys, Routing & Limits, Usage, Connections, Activity & Settings |
| `/` | Focus view search input |
| `?` | Open Keyboard Shortcuts overlay |
| `r` | Refresh current view from `tamumuxd` |
| `Esc` | Close active modal or confirmation dialog |
| `Tab` / `Shift+Tab` | Standard accessible focus navigation with visible focus rings |
| `Ctrl+Q` / `Cmd+Q` | Quit Desktop window (keeps `tamumuxd` running in background) |
| Menu -> Service -> Start / Stop | Start or cleanly drain & stop the background gateway |
| Menu -> Service -> Copy Endpoint URL | Copy `http://127.0.0.1:<port>/v1` to clipboard |
