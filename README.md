# deepseek-agy

Run **DeepSeek V4.1 Flash** (`deepseek-flash`) — and optionally **DeepSeek V4 Pro** (`deepseek-v4-pro`) — inside **Antigravity Desktop 2.0**, while every native Google and Claude request keeps flowing to Google byte for byte.

`deepseek-agy` is a single, zero-dependency Go binary for **macOS and Windows** that exposes DeepSeek through Antigravity's own model picker. It binds to loopback only, needs exactly one credential, and never patches the Antigravity installation, shell profiles (`~/.zshrc`, PowerShell `$PROFILE`), `LaunchAgents`, the Windows Registry or `PATH`, the macOS Keychain, or the Windows certificate store.

- **Zero external Go dependencies** — Go 1.26 standard library only (including native Win32 DLL calls via `syscall` on Windows); `go.mod` has no `require` lines.
- **One credential** — your DeepSeek API key, stored once with `auth login` (`0600` on macOS/Unix; user-profile NTFS ACLs in `%APPDATA%\deepseek-agy` on Windows), or supplied per shell with `DEEPSEEK_API_KEY`.
- **Lossless native passthrough** — Google and Claude traffic is forwarded byte for byte, including streaming and gRPC.
- **Native picker icon** — the DeepSeek whale SVG is embedded in the binary and served through `ModelDetails.iconDetails`, so the model shows DeepSeek's own logo in Antigravity's model picker on every platform.
- **No tier-gate bypasses** — no synthetic Orchestrator models or entitlement flags.
- **No secrets in output** — commands print a masked key at most, and `DEEPSEEK_API_KEY` is stripped from Antigravity's child environment (case-insensitively on Windows).

## Quick Start

### 1. Install

Prebuilt binaries (`windows/amd64`, `darwin/arm64`, `darwin/amd64`, `linux/amd64`) are attached to every [GitHub release](https://github.com/hoangnecon/deepseek-agy/releases). Everything below builds from source.

#### macOS / Unix

```bash
# From a checkout:
make install          # builds and installs to ~/.local/bin/deepseek-agy

# Or straight from the module:
go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest
```

Put `~/.local/bin` (or your `$GOBIN`) on `PATH`. `make install PREFIX=/usr/local` installs elsewhere; `make uninstall` removes the binary.

#### Windows (PowerShell)

```powershell
# From a checkout:
.\scripts\install.ps1          # builds and installs to %USERPROFILE%\.local\bin\deepseek-agy.exe

# Or straight from the module:
go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest
```

`.\scripts\install.ps1` supports `-Prefix <dir>` (default `$env:USERPROFILE\.local`), `-NoBuild` (install a prebuilt `deepseek-agy.exe` from the repo root), and `-Uninstall`. It never modifies `$PROFILE`, the Windows Registry, or `PATH`; if `<Prefix>\bin` is not already on `PATH`, it prints the manual command to add it.

### 2. Store your API key once

```bash
deepseek-agy auth login
```

Paste the key at the prompt (input is hidden via `stty -echo` on macOS/Unix or the Win32 Console API on Windows). It is verified against DeepSeek before anything is written, then saved to `credentials.json` (`0600` on macOS/Unix; `%APPDATA%\deepseek-agy\credentials.json` under Windows user-profile NTFS ACLs). `deepseek-agy auth status` shows it masked along with your models and balance, and `deepseek-agy auth logout` deletes it.

Non-interactive shells can use `deepseek-agy auth login --stdin < key.txt` (macOS/Unix) or `Get-Content key.txt | deepseek-agy auth login --stdin` (Windows PowerShell), and `--no-verify` stores a key without a network check.

### 3. Launch Antigravity

```bash
# macOS / Unix (or Windows once installed on PATH):
deepseek-agy launch

# Windows from a checkout without installing:
.\scripts\launch-agy.ps1
```

This starts the gateway on `127.0.0.1:24181` if it is not already healthy, then opens Antigravity with its endpoint environment pointing at the gateway. Stop with `Ctrl+C` in that terminal to shut the gateway down.

If Antigravity is already running, Electron single-instance behavior would drop the injected environment, so `launch` stops and tells you: quit with `Cmd+Q` (macOS) or `Alt+F4` (Windows), or run `deepseek-agy launch --restart` to request a graceful quit (AppleScript `osascript` on macOS, Win32 `WM_CLOSE` on Windows — never `SIGKILL`, `TerminateProcess`, or `taskkill /F`), wait for the app to exit, and relaunch.

Prefer environment variables? `export DEEPSEEK_API_KEY="sk-..."` (macOS/Unix) or `$env:DEEPSEEK_API_KEY = "sk-..."` (Windows PowerShell) works everywhere and takes precedence over the stored file.

## CLI Reference

| Command | Flags | Purpose |
|---|---|---|
| `deepseek-agy auth login` | `--key <key>`, `--stdin`, `--no-verify` | Verify and store the API key in `credentials.json` (`0600` on Unix; user-profile ACLs on Windows); prompts with echo disabled when stdin is a terminal |
| `deepseek-agy auth status` | `--json`, `--offline` | Show key source (`env`/`file`/`none`), masked key, config paths, models, and balance |
| `deepseek-agy auth logout` | — | Delete the stored key; warns if `DEEPSEEK_API_KEY` is still exported |
| `deepseek-agy config show` | `--json` | Print the effective configuration; never the API key |
| `deepseek-agy config set` | `<key> <value>` | Store `host`, `port`, `enable-pro`, `no-fast`, or `app-path` after validation |
| `deepseek-agy config unset` | `<key>` | Drop one stored setting so its built-in default applies again |
| `deepseek-agy config path` | — | Print the config dir, `config.json`, `credentials.json`, and `certs/` paths |
| `deepseek-agy launch` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--app <path>`, `--restart` | Start the gateway if needed, verify `/healthz`, scrub the child environment, launch Antigravity |
| `deepseek-agy serve` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--allow-passthrough-only` | Run the dual HTTP/TLS gateway standalone |
| `deepseek-agy doctor` | `--host`, `--port`, `--json` | Check runtime, Antigravity app, local CA, `/healthz` identity, and live `GET /models` |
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
| Antigravity app | `DEEPSEEK_AGY_APP_PATH` | `app-path` | **macOS:** `/Applications/Antigravity 2.app`<br>**Windows:** `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe` (auto-detected) |
| API key | `DEEPSEEK_API_KEY` | — (use `auth login`) | none |
| Config directory | `DEEPSEEK_AGY_CONFIG_DIR` | — | `os.UserConfigDir()` + `deepseek-agy` (`~/Library/Application Support/deepseek-agy` on macOS; `%APPDATA%\deepseek-agy` on Windows) |

On Windows, the default `app-path` auto-detects the first existing installation among:

1. `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe`
2. `%LOCALAPPDATA%\Programs\Antigravity 2\Antigravity.exe`
3. `%LOCALAPPDATA%\Programs\Antigravity\Antigravity.exe`
4. `%ProgramFiles%\Antigravity\Antigravity.exe`
5. `%ProgramFiles%\Antigravity 2\Antigravity.exe`

`--app`, `DEEPSEEK_AGY_APP_PATH`, and `config set app-path` accept either the `Antigravity.exe` path or its install directory on Windows.

State lives in the config directory:

- `config.json` — non-secret settings (mode `0644` on macOS/Unix).
- `credentials.json` — the API key. On macOS/Unix it is written with mode `0600` and refused if readable by group or others (`auth status` shows the `chmod 600` fix, and `auth login` rewrites it with `0600`). On Windows, access is governed by the user's profile NTFS ACLs on `%APPDATA%\deepseek-agy`.
- `certs/` — the local CA, loopback server certificate, and `ca-bundle.pem` used for `SSL_CERT_FILE`. On macOS/Unix, system roots are read from system CA bundle paths; on Windows, system roots are exported from the Windows `ROOT` certificate store via `crypt32.dll` (nothing is ever installed into the Windows certificate store or macOS Keychain).

`deepseek-agy config path` prints all four locations.

## Documentation

- [Documentation hub](docs/README.md) — index of architecture, security, and protocol specifications.
- [Architecture](docs/architecture.md) — listener, routing, passthrough proofs, and the Gemini↔DeepSeek translation pipeline.
- [Security model](docs/security.md) — trust boundaries, credential hygiene, and explicit non-goals.
- [Changelog](CHANGELOG.md) — release history and version notes.

## Development

### macOS / Unix

```bash
make build          # build ./deepseek-agy
make build-windows  # cross-compile ./deepseek-agy.exe (windows/amd64)
make test           # go test -count=1 -race ./...
make vet            # go vet ./...
make doctor         # run the doctor against the current configuration
```

### Windows (PowerShell)

```powershell
go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy
go test -count=1 ./...     # add -race when CGO/gcc is available
go vet ./...
go run ./cmd/deepseek-agy doctor
```

Convenience launch wrappers (`scripts/launch-agy.sh` on macOS/Unix, `scripts/launch-agy.ps1` in Windows PowerShell 5.1+/7+, and `scripts/launch-agy.cmd` in Windows CMD) all forward arguments to `deepseek-agy launch`, preferring a local repo build, then an installed binary on `PATH`, and otherwise falling back to `go run ./cmd/deepseek-agy launch`.

## License

[MIT](LICENSE) © 2026 hoangnecon
