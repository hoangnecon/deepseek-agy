# deepseek-agy

Run **DeepSeek V4.1 Flash** (`deepseek-flash`) — and optionally **DeepSeek V4 Pro** (`deepseek-v4-pro`) — inside **Antigravity Desktop 2.0**, while every native Google and Claude request keeps flowing to Google byte for byte.

`deepseek-agy` is a single, zero-dependency Go binary that exposes DeepSeek through Antigravity's own model picker. It binds to loopback only, needs exactly one credential, and never patches the app bundle, shell profiles, `LaunchAgents`, or the macOS Keychain.

- **Zero external Go dependencies** — Go 1.26 standard library only; `go.mod` has no `require` lines.
- **One credential** — your DeepSeek API key, stored once with `auth login` in a `0600` file, or supplied per shell with `DEEPSEEK_API_KEY`.
- **Lossless native passthrough** — Google and Claude traffic is forwarded byte for byte, including streaming and gRPC.
- **No tier-gate bypasses** — no synthetic Orchestrator models or entitlement flags.
- **No secrets in output** — commands print a masked key at most, and `DEEPSEEK_API_KEY` is stripped from Antigravity's child environment.

## Quick Start

### 1. Install

```bash
# From a checkout:
make install          # builds and installs to ~/.local/bin/deepseek-agy

# Or straight from the module:
go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest
```

Put `~/.local/bin` (or your `$GOBIN`) on `PATH`. `make install PREFIX=/usr/local` installs elsewhere; `make uninstall` removes the binary.

### 2. Store your API key once

```bash
deepseek-agy auth login
```

Paste the key at the prompt (input is hidden). It is verified against DeepSeek before anything is written, then saved to `credentials.json` with mode `0600`. `deepseek-agy auth status` shows it masked along with your models and balance, and `deepseek-agy auth logout` deletes it.

Non-interactive shells can use `deepseek-agy auth login --stdin < key.txt`, and `--no-verify` stores a key without a network check.

### 3. Launch Antigravity

```bash
deepseek-agy launch
```

This starts the gateway on `127.0.0.1:24181` if it is not already healthy, then opens Antigravity with its endpoint environment pointing at the gateway. Stop with `Ctrl+C` in that terminal to shut the gateway down.

If Antigravity is already running, macOS Electron single-instance behavior would drop the injected environment, so `launch` stops and tells you: quit with `Cmd+Q`, or run `deepseek-agy launch --restart` to request a graceful quit (AppleScript, never `SIGKILL`), wait for the app to exit, and relaunch.

Prefer environment variables? `export DEEPSEEK_API_KEY="sk-..."` works everywhere and takes precedence over the stored file.

## CLI Reference

| Command | Flags | Purpose |
|---|---|---|
| `deepseek-agy auth login` | `--key <key>`, `--stdin`, `--no-verify` | Verify and store the API key in `credentials.json` (`0600`); prompts with echo disabled when stdin is a terminal |
| `deepseek-agy auth status` | `--json`, `--offline` | Show key source (`env`/`file`/`none`), masked key, config paths, models, and balance |
| `deepseek-agy auth logout` | — | Delete the stored key; warns if `DEEPSEEK_API_KEY` is still exported |
| `deepseek-agy config show` | `--json` | Print the effective configuration; never the API key |
| `deepseek-agy config set` | `<key> <value>` | Store `host`, `port`, `enable-pro`, `no-fast`, or `app-path` after validation |
| `deepseek-agy config unset` | `<key>` | Drop one stored setting so its built-in default applies again |
| `deepseek-agy config path` | — | Print the config dir, `config.json`, `credentials.json`, and `certs/` paths |
| `deepseek-agy launch` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--app <path>`, `--restart` | Start the gateway if needed, verify `/healthz`, scrub the child environment, launch Antigravity |
| `deepseek-agy serve` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--allow-passthrough-only` | Run the dual HTTP/TLS gateway standalone |
| `deepseek-agy doctor` | `--host`, `--port`, `--json` | Check runtime, app bundle, local CA, `/healthz` identity, and live `GET /models` |
| `deepseek-agy smoke` | `--enable-pro` | Run the minimal-token DeepSeek protocol probes from the spec |
| `deepseek-agy version` | — | Print binary version, Go version, and target spec revision |

Flags always win over environment variables, which win over `config.json`.

## Configuration

Settings are resolved in this order: **CLI flag → environment variable → `config.json` → built-in default**.

| Setting | Environment variable | `config set` key | Default |
|---|---|---|---|
| Bind host | `DEEPSEEK_AGY_HOST` | `host` | `127.0.0.1` |
| Bind port | `DEEPSEEK_AGY_PORT` | `port` | `24181` |
| Enable `deepseek-v4-pro` | `DEEPSEEK_ENABLE_PRO` | `enable-pro` | `false` |
| Hide `deepseek-flash-fast` | `DEEPSEEK_DISABLE_FAST` | `no-fast` | `false` |
| Antigravity bundle | `DEEPSEEK_AGY_APP_PATH` | `app-path` | `/Applications/Antigravity 2.app` |
| API key | `DEEPSEEK_API_KEY` | — (use `auth login`) | none |
| Config directory | `DEEPSEEK_AGY_CONFIG_DIR` | — | platform user config dir + `deepseek-agy` |

State lives in the config directory:

- `config.json` — non-secret settings, mode `0644`.
- `credentials.json` — the API key, mode `0600`; a file readable by group or others is refused. `auth status` tells you how to fix it, and `auth login` rewrites it with `0600`.
- `certs/` — the local CA and server certificate used for `SSL_CERT_FILE`.

`deepseek-agy config path` prints all four locations.

## Documentation

- [Documentation hub](docs/README.md) — index of architecture, security, and protocol specifications.
- [Architecture](docs/architecture.md) — listener, routing, passthrough proofs, and the Gemini↔DeepSeek translation pipeline.
- [Security model](docs/security.md) — trust boundaries, credential hygiene, and explicit non-goals.

## Development

```bash
make build      # build ./deepseek-agy
make test       # go test -count=1 -race ./...
make vet        # go vet ./...
make doctor     # run the doctor against the current configuration
```

`scripts/launch-agy.sh` is a thin wrapper around `deepseek-agy launch`; it prefers a local build, then a binary on `PATH`, and otherwise runs the source with `go run`.

## License

[MIT](LICENSE) © 2026 hoangnecon
