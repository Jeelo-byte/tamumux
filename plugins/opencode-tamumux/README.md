# opencode-tamumux

Read-only companion plugin and `/tamumux-status` slash command for [OpenCode](https://opencode.ai) when connected to a local [TamuMux](https://github.com/Jeelo-byte/tamumux) gateway (`http://127.0.0.1:4000`).

## Features

- Checks local loopback gateway health (`/healthz` strictly on `127.0.0.1` / `localhost`).
- Adds the `/tamumux-status` command for inspecting budget buckets, spend, and service state without exposing secrets.
- Enforces a strict read-only command allowlist so model-callable tools cannot mutate accounts, keys, routing, or updates, and cannot invoke `tamumux keys local-copy`.

## Build & Test

```bash
npm run build
npm test
```

## Installation

Install automatically via TamuMux Desktop (**Connections → OpenCode → Setup**) or the CLI:

```bash
tamumux opencode install
```
