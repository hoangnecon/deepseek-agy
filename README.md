# deepseek-agy

Add **DeepSeek V4.1 Flash** (and optionally **DeepSeek V4 Pro**) to **Antigravity
Desktop 2.0**'s own model picker. Google and Claude requests still go to Google
untouched.

`deepseek-agy` is a single Go binary for **macOS and Windows**. It listens on
loopback only, needs one credential (a DeepSeek API key), and leaves the
Antigravity installation alone: no patched bundles, no shell profile edits, no
registry writes, no Keychain or certificate store changes.

What it does:

- DeepSeek models appear in Antigravity's model list, with the DeepSeek logo.
- Google and Claude traffic passes through unchanged, streaming and gRPC
  included.
- Uses only the Go standard library; `go.mod` has no `require` lines.
- Reads the API key from one file or one environment variable, never prints it,
  and removes it from Antigravity's child environment.
- Does not invent Orchestrator models or set entitlement flags.

## Quick start

### 1. Install

Prebuilt binaries for `windows/amd64`, `darwin/arm64`, `darwin/amd64` and
`linux/amd64` are attached to each [release](https://github.com/hoangnecon/deepseek-agy/releases).
Otherwise build from source.

macOS / Unix:

```bash
make install          # builds and installs to ~/.local/bin/deepseek-agy

go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest
```

Put `~/.local/bin` (or `$GOBIN`) on `PATH`. `make install PREFIX=/usr/local`
installs elsewhere, and `make uninstall` removes the binary.

Windows (PowerShell):

```powershell
.\scripts\install.ps1     # builds and installs to %USERPROFILE%\.local\bin\deepseek-agy.exe

go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest
```

`install.ps1` takes `-Prefix <dir>` (default `$env:USERPROFILE\.local`),
`-NoBuild` (install a prebuilt `deepseek-agy.exe` from the repo root) and
`-Uninstall`. It does not touch `$PROFILE`, the registry or `PATH`. If
`<Prefix>\bin` is not on `PATH` it prints the line to add.

### 2. Store the API key

```bash
deepseek-agy auth login
```

Paste the key at the prompt. Input is hidden (`stty -echo` on macOS/Unix, the
Win32 console API on Windows). The key is checked against DeepSeek before it is
written, then saved to `credentials.json`: mode `0600` on macOS/Unix,
`%APPDATA%\deepseek-agy` under your profile ACLs on Windows. `auth status` shows
it masked along with your models and balance; `auth logout` deletes it.

Non-interactive shells can use `deepseek-agy auth login --stdin < key.txt`
(macOS/Unix) or `Get-Content key.txt | deepseek-agy auth login --stdin`
(Windows PowerShell). `--no-verify` stores a key without a network check.

### 3. Launch Antigravity

```bash
deepseek-agy launch
```

```powershell
.\scripts\launch-agy.ps1    # Windows, straight from a checkout
```

This starts the gateway on `127.0.0.1:24181` if `/healthz` is not answering
yet, then opens Antigravity with its endpoint variables pointed at the gateway.
The command keeps running; stop it with `Ctrl+C` to shut the gateway down.

If Antigravity is already open, Electron's single-instance behavior would drop
the injected environment, so `launch` stops and asks you to quit the app
(`Cmd+Q` on macOS, `Alt+F4` on Windows). `deepseek-agy launch --restart` does
that for you: it sends a normal quit request (AppleScript on macOS, `WM_CLOSE`
on Windows), waits for the process to exit, then relaunches. It never
force-kills the app.

You can skip the credential file and export `DEEPSEEK_API_KEY` instead (macOS:
`export DEEPSEEK_API_KEY="sk-..."`, Windows: `$env:DEEPSEEK_API_KEY = "sk-..."`).
The environment wins over the stored file.

## CLI reference

| Command | Flags | Purpose |
|---|---|---|
| `deepseek-agy auth login` | `--key <key>`, `--stdin`, `--no-verify` | Verify and store the API key; prompts with echo disabled |
| `deepseek-agy auth status` | `--json`, `--offline` | Show key source (`env`/`file`/`none`), masked key, config paths, models and balance |
| `deepseek-agy auth logout` | none | Delete the stored key; warns if `DEEPSEEK_API_KEY` is still exported |
| `deepseek-agy config show` | `--json` | Print the effective configuration, never the API key |
| `deepseek-agy config set` | `<key> <value>` | Store `host`, `port`, `enable-pro`, `no-fast` or `app-path` after validation |
| `deepseek-agy config unset` | `<key>` | Drop a stored setting so its default applies again |
| `deepseek-agy config path` | none | Print the config dir, `config.json`, `credentials.json` and `certs/` |
| `deepseek-agy launch` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--app <path>`, `--restart` | Start the gateway if needed, check `/healthz`, scrub the child environment, open Antigravity |
| `deepseek-agy serve` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--allow-passthrough-only` | Run the dual HTTP/TLS gateway on its own |
| `deepseek-agy doctor` | `--host`, `--port`, `--json` | Check runtime, Antigravity app, local CA, `/healthz` identity and a live `GET /models` |
| `deepseek-agy smoke` | `--enable-pro` | Run the minimal-token DeepSeek protocol probes |
| `deepseek-agy version` | none | Print binary version, Go version and spec revision |

Flags win over environment variables, which win over `config.json`.

## Configuration

Settings resolve in this order: CLI flag, environment variable, `config.json`,
built-in default.

| Setting | Environment variable | `config set` key | Default |
|---|---|---|---|
| Bind host | `DEEPSEEK_AGY_HOST` | `host` | `127.0.0.1` |
| Bind port | `DEEPSEEK_AGY_PORT` | `port` | `24181` |
| Enable `deepseek-v4-pro` | `DEEPSEEK_ENABLE_PRO` | `enable-pro` | `false` |
| Hide `deepseek-flash-fast` | `DEEPSEEK_DISABLE_FAST` | `no-fast` | `false` |
| Antigravity app | `DEEPSEEK_AGY_APP_PATH` | `app-path` | macOS: `/Applications/Antigravity 2.app`<br>Windows: auto-detected (see below) |
| API key | `DEEPSEEK_API_KEY` | none (use `auth login`) | none |
| Config directory | `DEEPSEEK_AGY_CONFIG_DIR` | none | `os.UserConfigDir()` + `deepseek-agy` (`~/Library/Application Support/deepseek-agy` on macOS, `%APPDATA%\deepseek-agy` on Windows) |

On Windows the default `app-path` uses the first install that exists:

1. `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe`
2. `%LOCALAPPDATA%\Programs\Antigravity 2\Antigravity.exe`
3. `%LOCALAPPDATA%\Programs\Antigravity\Antigravity.exe`
4. `%ProgramFiles%\Antigravity\Antigravity.exe`
5. `%ProgramFiles%\Antigravity 2\Antigravity.exe`

`--app`, `DEEPSEEK_AGY_APP_PATH` and `config set app-path` accept either the
`Antigravity.exe` path or its install directory on Windows.

State lives in the config directory:

- `config.json`: non-secret settings (mode `0644` on macOS/Unix).
- `credentials.json`: the API key. On macOS/Unix it is written with mode `0600`
  and refused if group or others can read it; `auth status` prints the
  `chmod 600` fix and `auth login` rewrites it correctly. On Windows, access is
  governed by your profile's NTFS ACLs.
- `certs/`: the local CA, the loopback server certificate, and `ca-bundle.pem`
  for `SSL_CERT_FILE`. On macOS/Unix system roots are read from the platform CA
  files; on Windows they are exported from the `ROOT` certificate store through
  `crypt32.dll`. Nothing is installed into the Windows store or the macOS
  Keychain.

`deepseek-agy config path` prints all four locations.

## Documentation

- [Documentation hub](docs/README.md): index of architecture, security and
  protocol specs.
- [Architecture](docs/architecture.md): listener, routing, passthrough proofs
  and the Gemini/DeepSeek translation pipeline.
- [Security model](docs/security.md): trust boundaries, credential handling and
  explicit non-goals.
- [Changelog](CHANGELOG.md): release history.

## Development

macOS / Unix:

```bash
make build          # build ./deepseek-agy
make build-windows  # cross-compile ./deepseek-agy.exe (windows/amd64)
make test           # go test -count=1 -race ./...
make vet            # go vet ./...
make doctor         # run the doctor against the current configuration
```

Windows (PowerShell):

```powershell
go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy
go test -count=1 ./...     # add -race when CGO and gcc are available
go vet ./...
go run ./cmd/deepseek-agy doctor
```

Launch wrappers (`scripts/launch-agy.sh` on macOS/Unix,
`scripts/launch-agy.ps1` on PowerShell 5.1+/7+, `scripts/launch-agy.cmd` on
Windows CMD) all forward their arguments to `deepseek-agy launch`. They prefer a
local build, then an installed binary on `PATH`, then `go run`.

## License

[MIT](LICENSE) © 2026 hoangnecon
