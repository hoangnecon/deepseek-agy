# Architecture

Deepseekagy is a single Go binary (`deepseek-agy`) for **macOS and Windows** that sits between Antigravity Desktop 2.0 and the internet. It does exactly two jobs:

1. **Get out of the way** of native Google and Claude traffic, which is forwarded byte for byte.
2. **Translate** Google Gemini `v1beta` requests for the models the operator mapped to DeepSeek, and translate DeepSeek's OpenAI-compatible responses back into Gemini responses.

Everything runs in one process on the loopback interface. There is no database, no external Go dependency (`go.mod` declares zero `require` directives; Windows OS integration uses pure stdlib `syscall` — `syscall.NewLazyDLL` for `kernel32.dll`/`user32.dll` and stdlib `syscall.Cert*` bindings to `crypt32.dll`), and no state on disk is required apart from a locally generated TLS CA bundle.

## 1. Overview

```mermaid
flowchart LR
    AGY["Antigravity Desktop 2.0"] --> LSN["Loopback listener 127.0.0.1:24181"]
    LSN --> PEEK{"first byte 0x16?"}
    PEEK -->|"TLS ClientHello"| TLS["TLS h2 + http/1.1"]
    PEEK -->|"plain HTTP"| PLAIN["HTTP/1.1"]
    TLS --> GUARD["BrowserGuard"]
    PLAIN --> GUARD
    GUARD --> DISPATCH["Path dispatcher"]
    DISPATCH -->|"/v1internal /v1alpha /v1main / gRPC"| PASS["Passthrough proxy"]
    DISPATCH -->|"/v1beta /v1 /models"| GEM["Gemini handler"]
    PASS --> UPSTREAM["CloudCode, AICode, Gemini upstream"]
    GEM -->|"deepseek-* model"| XREQ["BuildChatRequest"]
    GEM -->|"native model + real key"| UPSTREAM
    XREQ --> DS["api.deepseek.com"]
    DS --> XRESP["StreamDeepSeekToGemini"]
    XRESP --> GEM
    XREQ <--> CACHE["replay cache"]
    XRESP <--> CACHE
```

The two halves are deliberately asymmetric. The passthrough half must not understand the payload; the translation half must understand both payloads precisely.

## 2. Listener and process model

| Concern | Implementation |
|---|---|
| Bind address | `127.0.0.1` by default, port `24181`; `config.Validate` rejects any non-loopback host (`internal/config/config.go`) |
| Dual protocol on one port | `tlsdual.WrapDualListener` accepts TCP, peeks one byte per connection, and wraps the connection in `tls.Server` when the byte is `0x16` (TLS ClientHello); otherwise it forwards plain HTTP (`internal/tlsdual/listener.go`) |
| Peek safety | Each peek runs in its own goroutine with a 5 s read deadline, so a silent client cannot stall `Accept`; the consumed byte is replayed by `prefixedConn` (`internal/tlsdual/listener.go`) |
| TLS parameters & CA bundle | `MinVersion: tls.VersionTLS12`, `NextProtos: ["h2", "http/1.1"]`, certificate for `127.0.0.1`, `::1`, `localhost` (`internal/tlsdual/certs.go`). `ca-bundle.pem` appends the local CA to system root certificates read from standard Unix CA files (`internal/tlsdual/certs_unix.go`) or exported from the Windows `ROOT` certificate store via stdlib `syscall.Cert*` bindings to `crypt32.dll` (`internal/tlsdual/certs_windows.go`), plus any `SSL_CERT_FILE` override |
| Server timeouts | `WriteTimeout: 0` (SSE and bidirectional gRPC must never be cut), `ReadHeaderTimeout: 15s`, `IdleTimeout: 120s` (`internal/server/server.go`) |
| Outbound client | `Timeout: 0`, `ForceAttemptHTTP2: true`, `ResponseHeaderTimeout: 180s`, `DisableCompression: true`, no redirect following (`internal/passthrough/passthrough.go`) |
| DeepSeek client | `ResponseHeaderTimeout` and a resettable idle watchdog of 12 minutes; the watchdog is reset by every byte read, so `: keep-alive` comments keep queued requests alive (`internal/deepseek/client.go`, `internal/config/config.go`) |

A single process serves both plain HTTP and HTTP/2-over-TLS. That is what allows the Antigravity voice channel (`Content-Type: application/grpc`, full-duplex HTTP/2) and ordinary REST/SSE traffic to share one injected base URL.

## 3. Request routing

`Server.dispatch` evaluates routes in this order (`internal/server/handlers.go`):

| Order | Match | Handler | Behaviour |
|---|---|---|---|
| 1 | `Content-Type: application/grpc*` | `handleGRPC` → `ProxyGRPC` | Streams the request body to the upstream without buffering (`ContentLength = -1`), clears connection deadlines, propagates HTTP/2 trailers as `http.TrailerPrefix` headers |
| 2 | `/v1internal:`, `/v1internal/` | `handleCloudCode` | `POST /v1internal:fetchAvailableModels` and `POST /v1internal:listExperiments` are augmented; every other path uses the buffered-with-fallback CloudCode proxy |
| 3 | `/v1alpha:`, `/v1alpha/`, `/v1beta:`, `/v1main:`, `/v1main/` | `handleAICode` | `GET …:fetchConfig` is augmented; everything else is a direct streaming passthrough |
| 4 | `/v1beta/`, `/v1/`, `/models`, `/models/` | `handleGemini` | Model discovery, `:countTokens`, `:generateContent`, `:streamGenerateContent` |
| 5 | `/` | inline | Identity JSON (`ok`, `service`, `caBundle`) |
| 6 | anything else | — | `404 NOT_FOUND` in the Gemini error envelope |

Gemini handling is auth-aware (`internal/server/handlers.go`):

- A request carrying a real Google credential (`x-goog-api-key`, `?key=`, or `Authorization: Bearer` that is not the placeholder) for a model the gateway does not own is passed straight through to `https://generativelanguage.googleapis.com`.
- The same request without a real credential gets a local `404 NOT_FOUND`, never a silent misroute to DeepSeek.
- A model that *is* mapped to DeepSeek is always handled locally, even when a real Google key is present; a disabled model (`deepseek-v4-pro` without `--enable-pro`, `*-fast` with `--no-fast`) returns `404` in that case as well (`internal/server/handlers.go`, covered by `TestDisabledProModelReturns404EvenWithRealKey`).
- Request bodies are capped at 48 MiB with `http.MaxBytesReader` and answered with `413` on overflow (`internal/config/config.go`).

`:countTokens` is answered locally by `translate.EstimateCountTokens` instead of calling DeepSeek, so token counting stays free and offline (`internal/translate/tokens.go`).

## 4. Native passthrough and cache preservation

The guarantee is narrow and testable: for native requests, the bytes that leave the gateway are the bytes the upstream produced, and the bytes that reach the upstream are the bytes Antigravity sent.

How that is enforced:

| Invariant | Implementation |
|---|---|
| No transparent decompression | `http.Transport{DisableCompression: true}`. Go's default would inject `Accept-Encoding: gzip`, transparently gunzip, and delete `Content-Encoding` and `Content-Length` (`internal/passthrough/passthrough.go`) |
| No body rewriting on native routes | Request bodies are forwarded unchanged (CloudCode bodies are buffered up to 64 MiB so a fallback can replay them); response bodies are streamed with a 16 KiB buffer and an immediate `Flush()`. Nothing is unmarshalled |
| Header fidelity | Hop-by-hop headers (`host`, `connection`, `keep-alive`, `proxy-connection`, `content-length`, `transfer-encoding`, `upgrade`, `te`) are stripped in both directions; `Accept-Encoding` and `Content-Encoding` are preserved |
| Redirects are upstream decisions | `CheckRedirect` returns `http.ErrUseLastResponse`, so a 3xx is relayed verbatim instead of being followed |
| Large uploads are not truncated | Beyond the 64 MiB buffer, the already-read prefix is chained with `io.MultiReader` and streamed to the primary upstream, so a chunked upload is never clipped (`internal/passthrough/passthrough.go`) |
| Non-pinning fallback | CloudCode tries `daily-cloudcode-pa` and falls back to `cloudcode-pa` only on network error or HTTP `401/403/404/>=500`; a fallback never changes the preference for later requests |
| gRPC stays full-duplex | The body is forwarded while it is still being read, deadlines are cleared with `http.NewResponseController`, and `Grpc-Status`/`Grpc-Message` trailers are copied |

### 4.1 Why prompt caches survive

Google's prompt cache and Antigravity's thought-signature validation both depend on receiving the *same* bytes, in the same encoding, with the same ordering. A proxy that re-serializes JSON changes key ordering and whitespace; one that silently decompresses changes `Content-Encoding` and `Content-Length`; one that follows redirects hides upstream behaviour. The three invariants above remove all three failure modes, so a native session's prompt cache is not invalidated by the proxy itself and users can switch models mid-conversation without `INVALID_THOUGHT_SIGNATURE`.

The translation half obeys the mirror rule for signatures: it emits only the documented base64 bypass sentinel on generated `functionCall` parts and never smuggles a DeepSeek or Anthropic blob into `Part.thoughtSignature` (see [Security](./security.md#7-hard-anti-goals)).

### 4.2 Proof

These tests assert byte identity rather than "it looked fine":

| Test | What it proves |
|---|---|
| `TestProxyDirectSHA256ByteIdentityPreservesGzipAndNativeBlobs` (`internal/passthrough/passthrough_test.go`) | Request body and response body SHA-256 are unchanged; a gzip response keeps `Content-Encoding: gzip`, its original compressed bytes, and custom headers; an uncompressed response keeps its exact whitespace and `thoughtSignature` bytes; a 3xx is relayed with its `Location` and body |
| `TestProxyAugmentedAcceptEncodingGzipAndRawFailOpenWhenUnmodified` (`internal/passthrough/passthrough_test.go`) | On augmented routes, an unmodified payload is returned as the exact original gzip bytes with `Content-Encoding` intact; a rewriter error fails open the same way; only an actual mutation strips `Content-Encoding` |
| `TestCloudCodeChunkedOverflow64MiBStreamsVerbatimViaMultiReader` (`internal/passthrough/passthrough_test.go`) | A chunked body over the 64 MiB buffer cap still reaches the upstream without truncation |
| `TestGRPCH2BidiStreamTrailersPreserved` (`internal/passthrough/passthrough_test.go`) | A bidirectional HTTP/2 gRPC stream keeps `Grpc-Status` and `Grpc-Message` trailers |
| `TestWrapDualListenerServesHTTPAndHTTPSH2OnSamePort` (`internal/tlsdual/tlsdual_test.go`) | Plain HTTP and HTTPS/h2 really are served from the same port |
| `TestRealGeminiAPIKeyRoutesDeepSeekAndPassthroughCorrectly` (`internal/server/server_test.go`) | Native models with a real key are forwarded, DeepSeek-mapped models are translated, and the two never cross |

## 5. Gemini to DeepSeek translation

### 5.1 Request path

`translate.BuildChatRequest` (`internal/translate/request.go`) performs these steps in order:

1. **Resolve effort.** Precedence is `@<effort>` in the model path, then `thinkingConfig.thinkingLevel`, then `thinkingConfig.thinkingBudget` (0 → disabled, ≤ 4096 → `low`, ≤ 24576 → `high`, otherwise `max`), then the model alias default. Aliases `minimal`/`medium`/`xhigh`/`ultra` are normalized to the canonical DeepSeek values (`low`/`high`/`max`) because only the canonical values are documented.
2. **Guard forced tool choice.** DeepSeek documents `tool_choice: "required"` and named choices as unsupported while thinking is enabled. When the resolved mode forces a call, the gateway flips the turn to `thinking: disabled` with `reasoning_effort: "none"` rather than risking an upstream `400`. (A live probe returned `200` with an empty `reasoning_content`, but the documented contract says `400`, so the gateway keeps the predictable path.)
3. **Map tool names.** Gemini and MCP names may contain characters DeepSeek rejects. `ToolNameMap` produces unique names from `[a-zA-Z0-9_-]`, at most 128 characters, deterministically reversible so responses can be mapped back (`internal/translate/toolnames.go`).
4. **Translate `toolConfig`.** `NONE` drops `tools` entirely when there is no tool history, otherwise sends `tools` with `tool_choice: "none"`; `ANY` with one allowed function sends a named choice, with several allowed functions filters the tool list and sends `"required"`; `VALIDATED` filters and sends `"auto"`; anything else maps to `"auto"`.
5. **Normalize schemas.** `parametersJsonSchema` wins over legacy `parameters`; `$schema` is removed, `type` is lowercased, string-encoded `int64` keywords (`minItems`, `maxLength`, …) become integers, and `type: object` always gets a `properties` object (`internal/translate/schema.go`).
6. **Convert contents.** `functionResponse` turns become `role: "tool"` messages (matched by id, else FIFO by name, else a synthesized id); model turns become `assistant` messages; inline or referenced images become `image_url` parts only for vision-capable wire models, and unsupported media is replaced by an explicit text note instead of being dropped silently; orphaned tool results are converted to user text (`internal/translate/request.go`).
7. **Sanitize pairing.** `SanitizeMessages` removes tool calls without results, converts orphan results to user messages, and moves `system` messages out from between an assistant tool-call message and its results, which is illegal on the DeepSeek wire (`internal/translate/sanitize.go`).
8. **Bound `max_tokens`.** Default is 8,192 (non-thinking), 65,536 (thinking), or 131,072 (`max` effort); `generationConfig.maxOutputTokens` is capped at 393,216; the result is finally capped at `max(1024, 1_048_576 − estimated prompt tokens)` (`internal/translate/request.go`, `internal/config/config.go`).
9. **Apply sampling rules.** In thinking mode `temperature` is omitted and `top_p` is only forwarded for `deepseek-flash`, clamped to `[0.95, 1.0]`; in non-thinking mode `temperature` is clamped to `[0, 2]` and `top_p` is only forwarded for `deepseek-v4-pro`.
10. **Honor JSON output.** `responseMimeType: application/json` becomes `response_format: {"type": "json_object"}` plus a compact schema instruction in the system prompt, because this endpoint does not support `json_schema` (`internal/translate/request.go`).

### 5.2 Response path

`translate.TranslateUnaryResponse` and `translate.StreamDeepSeekToGemini` (`internal/translate/response.go`) emit Gemini `GenerateContentResponse` frames:

- Reasoning deltas become `parts: [{text, thought: true}]` when `includeThoughts` is not disabled; answer deltas become plain text parts.
- Streamed `delta.tool_calls` fragments are accumulated per `index` and emitted as one final `functionCall` batch, with `PlaceholderThoughtSignature` on the first part only.
- `finish_reason` maps as follows: `stop`/`tool_calls`/empty → `STOP`; `length` → `MAX_TOKENS`; `content_filter` → `SAFETY`; `insufficient_system_resource`/`aborted` and unknown values → `OTHER` with a `finishMessage`.
- Usage maps to `promptTokenCount`, `candidatesTokenCount` (completion minus reasoning), `thoughtsTokenCount`, `cachedContentTokenCount`, and `totalTokenCount`.
- Stream framing follows Gemini, not OpenAI: SSE frames are `data: <json>\n\n` with **no** `[DONE]` sentinel, and `alt!=sse` writes a progressive JSON array. Headers are committed only when the first frame is ready, so an upstream failure before that point is still returned as a real HTTP error status (`internal/gemini/stream.go`).
- A stream that ends without a `finish_reason`, a mid-stream `error` frame, or a downstream write failure aborts the response instead of being reported as a clean `STOP`. In array mode the closing `]` is deliberately omitted so a client decoder fails loudly rather than accepting a truncated array.

## 6. `reasoning_content` replay cache

DeepSeek rejects a tool-calling assistant turn whose `reasoning_content` is missing while thinking mode is on (verified live; see [DeepSeek §9.1](./specs/deepseek-v4-api.md#91-live-verification-results-2026-12-05)). Antigravity may not resend that text after compaction or after a model switch, so the gateway resolves `reasoning_content` in three tiers:

| Tier | Source | Where |
|---|---|---|
| 1 | Thought parts already present in the Gemini conversation (`Part.thought: true`) | `convertContents` in `internal/translate/request.go` |
| 2 | Bounded in-memory cache keyed by tool-call id, function name + canonical args, session + visible text, or visible text alone | `replay.Cache.LookupTurn` in `internal/replay/cache.go` |
| 3 | Deterministic empty string, so the field is always present on assistant messages when the request carries tools | `convertContents` fallback |

Responses populate the cache on both paths (`StoreTurn` is called by `TranslateUnaryResponse` and by `StreamDeepSeekToGemini` when reasoning text was produced). Bounds are 4,096 entries, 32 MiB, and a 24-hour TTL, with LRU eviction and a mutex around all access. Lookup order is: tool-call id → function name plus canonical arguments → session plus text → text.

Tier 3 is intentionally a plain empty string rather than an invented summary: it satisfies the wire requirement without fabricating model reasoning, and it keeps replay deterministic.

## 7. Model catalog injection

`internal/catalog/catalog.go` augments cloud model metadata so the DeepSeek models appear in Antigravity's picker as first-class entries.

- **Slots.** Unused `MODEL_PLACEHOLDER_M334` … `M365` values are allocated (32 maximum) from the slots the account is not already using.
- **Variants.** Each enabled family gets `byom/<alias>-low`, `-high`, and `-xhigh` entries plus a `byom/<alias>-fast` non-thinking entry unless `--no-fast` is set. Thinking variants advertise 65,536 output tokens (131,072 for `xhigh`); the fast variant advertises 8,192.
- **Grouping.** A `groupedModels["byom/<alias>"]` record declares `defaultThinkingSuffix: "high"` and the supported suffixes, which is what turns three entries into one picker row with an effort selector.
- **Ordering.** Injected keys are appended to the `Recommended` → `Models` group of `agentModelSorts`, with the default `high` variant placed first among the injected keys so the picker selects it by default.
- **Capabilities.** Entries declare `supportsImages` only for `deepseek-flash`, and `supportedMimeTypes` is `text/plain` plus `image/png`, `image/jpeg`, `image/webp`, `image/gif` when vision is enabled.
- **Catalog budget.** Entries advertise `maxTokens` of 1,032,192 (thinking) or 1,040,000 (fast). Antigravity compacts a conversation at `maxTokens − max(maxOutputTokens, 40000)`, so those values place the compaction threshold at roughly 966K tokens for thinking variants and 1,000K for the non-thinking variant — inside DeepSeek's 1,048,576-token window, with room left for the next turn.
- **Picker icon.** Entries include `iconDetails` (`uri` and `darkUri`) carrying the embedded DeepSeek SVG (`internal/catalog/deepseek.svg`) encoded as a whitespace-free `data:image/svg+xml;base64,…` URI, so Antigravity renders the DeepSeek logo offline in both light and dark themes without external CDN calls or app patching.

Two of the three augmented endpoints are **not** catalog builders: `InjectExperiments` and `InjectAICodeConfig` only append the DeepSeek keys to an `orchestrator-model-roles` flag that the account already returned. If the flag is absent, the response is returned byte-identically and no entitlement is synthesized. This is a hard anti-goal, not a configuration option.

## 8. CLI surface

`cmd/deepseek-agy/main.go` dispatches seven commands, two of which (`auth`, `config`) are subgroups. The Go module path is `github.com/hoangnecon/deepseek-agy`, so the binary can be installed with `go install github.com/hoangnecon/deepseek-agy/cmd/deepseek-agy@latest`, `make install` on macOS/Unix (default `~/.local/bin`), or `.\scripts\install.ps1` on Windows (default `%USERPROFILE%\.local\bin`).

| Command | Flags | Purpose |
|---|---|---|
| `auth login` | `--key`, `--stdin`, `--no-verify` | Verify the key with `ListModels`, then store it in `<config dir>/credentials.json` (`0600` on Unix; user-profile NTFS ACLs on Windows). Prompts with echo disabled when stdin is a terminal (`stty -echo` on Unix in `auth_unix.go`, Win32 Console API `GetConsoleMode`/`SetConsoleMode` clearing `ENABLE_ECHO_INPUT` on Windows in `auth_windows.go`); `--no-verify` skips the network check |
| `auth status` | `--json`, `--offline` | Report the key source (`env`, `file`, `none`), masked key, config paths, available models, and balance. `--offline` makes no network calls; on Unix, insecure credentials permissions are reported with a `chmod 600` hint |
| `auth logout` | — | Delete the stored credentials file (idempotent) and warn if the shell still exports `DEEPSEEK_API_KEY` |
| `config show` | `--json` | Print effective non-secret settings; the report type has no key field, so a key cannot be printed |
| `config set` | `<key> <value>` | Validate and persist `host`, `port`, `enable-pro`, `no-fast`, or `app-path` in `config.json` |
| `config unset` | `<key>` | Clear one stored field, leaving the others intact |
| `config path` | — | Print the config directory (`~/Library/Application Support/deepseek-agy` on macOS; `%APPDATA%\deepseek-agy` on Windows), `config.json`, `credentials.json`, and `certs/` |
| `serve` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--allow-passthrough-only` | Run the gateway standalone; `GET /healthz` reports `ok`, `service`, `caBundle` |
| `launch` | `--host`, `--port`, `--enable-pro`, `--no-fast`, `--app`, `--restart` | Validate or start the gateway, then launch Antigravity with a scrubbed child environment |
| `doctor` | `--host`, `--port`, `--json` | Check the Antigravity executable, certificate files (and POSIX permissions on Unix), `/healthz` identity, and the DeepSeek key via `GET /models` |
| `smoke` | `--enable-pro` | Run the seven minimal-token DeepSeek V4.1 protocol probes from the API specification |
| `version` | — | Print gateway version, Go version, and spec revision |

Settings resolve as **CLI flag > environment variable > stored file > default** (`config.LoadEffective` in `internal/config/config.go`). Environment: `DEEPSEEK_API_KEY` (takes precedence over the stored key and reports `keySource: "env"`), `DEEPSEEK_AGY_CONFIG_DIR`, `DEEPSEEK_AGY_HOST`, `DEEPSEEK_AGY_PORT`, `DEEPSEEK_ENABLE_PRO`, `DEEPSEEK_DISABLE_FAST`, `DEEPSEEK_AGY_APP_PATH`. An empty value counts as unset, so a stored setting survives `DEEPSEEK_ENABLE_PRO=""`.

Default Antigravity path resolution is platform-aware (`config.DefaultAppPathForEnv` in `internal/config/default_app_other.go` and `default_app_windows.go`, paired with `resolveAppExecutable` in `cmd/deepseek-agy/platform_unix.go` and `platform_windows.go`):

- **macOS:** `/Applications/Antigravity 2.app` (resolves `<app-path>/Contents/MacOS/Antigravity`).
- **Windows:** auto-detects the first existing executable among `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe`, `%LOCALAPPDATA%\Programs\Antigravity 2\Antigravity.exe`, `%LOCALAPPDATA%\Programs\Antigravity\Antigravity.exe`, `%ProgramFiles%\Antigravity\Antigravity.exe`, and `%ProgramFiles%\Antigravity 2\Antigravity.exe` (falling back to `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe`). `--app` and `app-path` accept either the `.exe` or its install directory.

`auth login` verifies the key with `GET /models` and, best effort, reads `GET /user/balance` to show the account balance; a failed balance lookup is a warning, not a login failure. `auth status` performs the same two calls unless `--offline` is set.

`launch` refuses to run when Antigravity is already open, because an Electron single-instance handoff silently discards the injected environment:

- **macOS (`cmd/deepseek-agy/platform_unix.go`):** detects running processes via `ps`; `--restart` requests a graceful quit through AppleScript (`osascript`, never `SIGKILL`), waits up to 10 s for exit, and relaunches.
- **Windows (`cmd/deepseek-agy/platform_windows.go`):** detects running processes via native Win32 process enumeration in `kernel32.dll` (`CreateToolhelp32Snapshot`, `Process32FirstW`/`Process32NextW`, `OpenProcess`, `QueryFullProcessImageNameW`), comparing normalized case-insensitive executable paths; `--restart` posts `WM_CLOSE` via `user32.dll` (`EnumWindows`, `GetWindowThreadProcessId`, `PostMessageW`) to windows owned by matching PIDs (never `TerminateProcess` or `taskkill /F`), waits up to 10 s, and relaunches.

`launch` also scrubs `DEEPSEEK_API_KEY` from the child environment (case-insensitively on Windows in `BuildAntigravityEnv`), refuses to reuse a listener whose `/healthz` identity or normalized `caBundle` path does not match (`cmd/deepseek-agy/launch.go`), and prints an optional terminal scrub snippet (`~/.zshrc` on macOS/Unix; PowerShell `$PROFILE` snippet plus CMD note on Windows) without editing any file.

## 9. Package map

| Package | Responsibility |
|---|---|
| `internal/config` | Platform-aware defaults (`default_app_windows.go`, `default_app_other.go`), layered config and credential store, loopback and SSRF validation, secret wrapper and redaction |
| `internal/gemini` | `v1beta` JSON types, path parser, SSE and JSON-array stream writer, error envelope and status mapping |
| `internal/deepseek` | Chat Completions types, HTTP/SSE client, idle watchdog, error decoding |
| `internal/translate` | Request and response translation, tool-name map, schema normalization, pairing sanitizer, token estimator |
| `internal/replay` | Bounded LRU + TTL cache for `reasoning_content` |
| `internal/passthrough` | Byte-for-byte HTTP and HTTP/2 gRPC proxy, augmented-route decoder, upstream fallback |
| `internal/tlsdual` | Local ECDSA CA and leaf certificate, combined CA bundle (Unix CA paths / Windows `ROOT` store via `crypt32.dll`), `0x16` peek listener |
| `internal/catalog` | Cloud catalog and experiment-flag augmentation |
| `internal/server` | Route dispatch, `BrowserGuard`, model allowlist, handler wiring |
| `cmd/deepseek-agy` | `auth` (`auth_unix.go`/`auth_windows.go`), `config`, `serve`, `launch` (`platform_unix.go`/`platform_windows.go`), `doctor`, `smoke`, `version` |

## 10. Verification

```sh
# macOS / Unix:
make vet
make test

# Windows (PowerShell):
go vet ./...
go test -count=1 ./...
```

The suite is organised so each architectural claim has a named test: byte identity and fail-open in `internal/passthrough`, dual-protocol, certificate reuse, and Windows `ROOT` store bundling in `internal/tlsdual`, effort precedence and replay tiers in `internal/translate`, eviction and concurrency in `internal/replay`, catalog slot allocation in `internal/catalog`, and end-to-end CloudCode catalog plus SSE/array streaming in `internal/server`.

Two runtime checks are worth running after any Antigravity update, because parts of the contract are undocumented (see [Security §8](./security.md#8-undocumented-internal-interface-caveat)):

```sh
deepseek-agy doctor
deepseek-agy smoke
```
