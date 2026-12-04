# Deepseekagy Documentation

Deepseekagy is a zero-dependency Go loopback gateway for **macOS and Windows** that lets **Antigravity Desktop 2.0** use **DeepSeek V4.1 Flash** (`deepseek-flash`) and optionally **DeepSeek V4 Pro** (`deepseek-v4-pro`) from its own model picker, while every native Google and Claude request continues to reach Google unmodified, byte for byte.

The gateway listens only on loopback, requires only `DEEPSEEK_API_KEY`, and never patches the Antigravity installation, shell profiles (`~/.zshrc`, PowerShell `$PROFILE`), `LaunchAgents`, the Windows Registry or `PATH`, the macOS Keychain, or the Windows certificate store.

## Start here

| Document | What it covers |
|---|---|
| [Architecture](./architecture.md) | Process model, dual HTTP/TLS listener, request routing, passthrough guarantees, Gemini ↔ DeepSeek translation, `reasoning_content` replay cache, catalog injection, CLI surface |
| [Security](./security.md) | Loopback-only binding, browser/CSRF guard, local CA and `SSL_CERT_FILE` handling, credential hygiene, hard anti-goals, residual risks |
| [Gemini v1beta wire & Antigravity contract](./specs/gemini-sse-and-agy-wire.md) | Official Gemini REST/SSE wire schema and the Antigravity CloudCode/AICode/gRPC invariants the gateway must honor |
| [DeepSeek V4/V4.1 API reference](./specs/deepseek-v4-api.md) | DeepSeek Chat Completions contract, thinking mode, tool calling, vision, errors, and live verification results |

## Official protocol sources

The two protobuf files below are stored verbatim so the wire contract can be checked offline; each was fetched from `googleapis/googleapis` (`master`, `google/ai/generativelanguage/v1beta/`).

| File | Upstream |
|---|---|
| [google-generative_service.proto](./specs/google-generative_service.proto) | [`generative_service.proto`](https://raw.githubusercontent.com/googleapis/googleapis/master/google/ai/generativelanguage/v1beta/generative_service.proto) |
| [google-content.proto](./specs/google-content.proto) | [`content.proto`](https://raw.githubusercontent.com/googleapis/googleapis/master/google/ai/generativelanguage/v1beta/content.proto) |

Live JSON behaviour that is absent from `master` `.proto` files (for example `ThinkingConfig.thinkingLevel` and the newer `FinishReason` values) is documented against the live `v1beta` Discovery document and `googleapis/go-genai` in the [wire specification](./specs/gemini-sse-and-agy-wire.md#3-exact-gemini-v1beta-json-wire-schema-verified).

## Verify locally

### macOS / Unix

```sh
make install        # build + install to $(PREFIX)/bin (default ~/.local/bin)
make vet
make test

deepseek-agy auth login      # verifies the key, stores it 0600 in <config dir>/credentials.json
deepseek-agy auth status     # keySource (env|file|none), models, balance; --offline skips calls
deepseek-agy doctor          # toolchain, Antigravity app, local CA bundle, /healthz, GET /models
deepseek-agy smoke           # Section 9 DeepSeek V4.1 protocol probes
```

### Windows (PowerShell)

```powershell
.\scripts\install.ps1        # build + install to %USERPROFILE%\.local\bin\deepseek-agy.exe
go vet ./...
go test -count=1 ./...

deepseek-agy auth login      # verifies the key, stores it in %APPDATA%\deepseek-agy\credentials.json
deepseek-agy auth status     # keySource (env|file|none), models, balance; --offline skips calls
deepseek-agy doctor          # toolchain, Antigravity app, local CA bundle, /healthz, GET /models
deepseek-agy smoke           # Section 9 DeepSeek V4.1 protocol probes
```

`deepseek-agy config set <key> <value>` persists `host`, `port`, `enable-pro`, `no-fast`, and `app-path` in `config.json` (`0644` on Unix, no secrets). Effective settings resolve as **CLI flag > environment variable > stored file > default**, and a non-empty `DEEPSEEK_API_KEY` always wins over the stored key. `deepseek-agy auth logout` removes the stored key; `make uninstall` (macOS/Unix) or `.\scripts\install.ps1 -Uninstall` (Windows) removes the installed binary.

Runtime usage and flags are documented in the [project README](../README.md) and in the [CLI surface](./architecture.md#8-cli-surface) table.

## Conventions

- All paths in these documents are repository-relative.
- Claims about the gateway are cited to the file and symbol that implements them.
- Claims about Google or DeepSeek wire behaviour are tagged **[VERIFIED]**, **[INFERRED]**, or **[UNKNOWN]** in the protocol specifications, and are never presented as verified without a source.
