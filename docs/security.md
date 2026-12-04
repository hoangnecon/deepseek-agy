# Security Model

This document states what the gateway protects, how, and what it explicitly does not protect. The design assumption is a **single-user macOS or Windows workstation**: the gateway is a convenience boundary for a local AI client, not a multi-tenant service and not a sandbox.

## 1. Trust boundaries

```mermaid
flowchart TB
    subgraph HOST["Local machine, single user session"]
        AGY["Antigravity 2.0 child process"]
        GW["deepseek-agy on 127.0.0.1"]
        CERTS["certificate directory (0700 on Unix / user-profile ACLs on Windows)"]
    end
    OTHER["Other local processes and browser pages"] -.->|"Origin and Host checks"| GW
    AGY -->|"injected loopback base URLs"| GW
    GW -->|"native traffic, untouched"| G["Google CloudCode and Gemini"]
    GW -->|"DEEPSEEK_API_KEY"| D["api.deepseek.com"]
    CERTS --- GW
```

Everything inside the local machine is assumed to be the same principal. Anything outside is untrusted. The interesting boundary is therefore not "who can reach the port" — loopback is reachable by every local process — but "what a browser page or a DNS-rebinding trick can make the port do".

## 2. Loopback-only binding

- `config.Validate` rejects any host that is not `127.0.0.1`, `::1`, or `localhost`, and rejects ports outside `1–65535` (`internal/config/config.go`).
- `--host` exists for IPv6 or alternate loopback addresses, not for opening the gateway to a LAN. There is no code path that binds a wildcard or a routable address.
- Ports are validated before the listener is created, and `launch` refuses to reuse a listener whose `/healthz` payload reports a different service or a different `caBundle` (`cmd/deepseek-agy/launch.go`; paths are compared case-insensitively on Windows). That prevents a stale or unrelated process on port 24181 from silently receiving traffic.

## 3. `BrowserGuard`

`BrowserGuard` wraps the entire mux (`internal/server/browserguard.go`, registered in `internal/server/server.go`). It exists to stop two attacks that loopback binding alone does not stop: cross-site request forgery from a page the user visits, and DNS rebinding of an attacker domain to `127.0.0.1`.

| Request shape | Result |
|---|---|
| No `Origin` and no `Sec-Fetch-Site` | Allowed. Native clients — Electron, the IDE language server, the `agy` CLI, gRPC — send neither header, and some send an upstream `Host` such as `daily-cloudcode-pa.googleapis.com:443` over TLS |
| Browser request (`Origin` and/or `Sec-Fetch-Site` present) with a non-loopback `Host` | `403 PERMISSION_DENIED` |
| `Sec-Fetch-Site` present and not `same-origin`, and not a VS Code webview origin | `403 PERMISSION_DENIED` |
| `Origin` absent while `Sec-Fetch-Site` is `same-origin`, or `Origin` same-origin, or `vscode-file://` / `vscode-webview://` | Allowed |
| `Origin: null` | `403 PERMISSION_DENIED` (sandboxed iframe and `file://` pattern) |
| Any other cross-origin browser request | `403 PERMISSION_DENIED` |

Rejections use the standard Gemini error envelope and do not echo untrusted header values back.

Two consequences are intentional and should be understood:

1. **This is not authentication.** A local process that sends no browser headers is allowed through by design. If malware already runs as the user, the port is not a defence.
2. **Non-browser clients are not `Host`-checked.** That is required for TLS SNI-style upstream hosts; it is safe only because the gateway is loopback-bound.

`TestBrowserGuardAllowsNonBrowserHostAndRejectsOriginNullDNSRebind` and the table-driven sub-tests in `internal/server/browserguard_test.go` pin this matrix.

## 4. Local CA and `SSL_CERT_FILE`

The Antigravity voice channel is gRPC over HTTP/2 with TLS, on the same loopback port as plain HTTP. A client will not speak TLS to `127.0.0.1` unless it trusts the certificate, so the gateway mints a private CA and a leaf certificate (`internal/tlsdual/certs.go`).

| Property | Value |
|---|---|
| Local CA | ECDSA P-256; certificate valid 10 years; `ca.key` mode `0600` and `ca.crt` mode `0644` on macOS/Unix (user-profile NTFS ACLs on Windows) |
| Leaf certificate | ECDSA P-256; valid 825 days; `server.key` mode `0600` and `server.crt` mode `0644` on macOS/Unix |
| Directory | `os.UserConfigDir()/deepseek-agy/certs` (`~/Library/Application Support/deepseek-agy/certs` on macOS; `%APPDATA%\deepseek-agy\certs` on Windows); mode `0700` (re-`chmod`ed on every start on macOS/Unix) |
| Leaf SANs | `IP:127.0.0.1`, `IP:::1`, `DNS:localhost` |
| Combined bundle | `ca-bundle.pem` (`0644` on macOS/Unix), containing the system root CAs **plus** the local CA. On macOS/Unix, system roots are read from platform CA files (`internal/tlsdual/certs_unix.go`); on Windows, system roots are exported from the Windows `ROOT` certificate store via stdlib `syscall.Cert*` bindings to `crypt32.dll` (`internal/tlsdual/certs_windows.go`, zero external dependencies). Any `SSL_CERT_FILE` override is also appended |
| Rotation | Certificates are regenerated when they expire within 30 days, or when the key algorithm, SANs, or CA signature no longer validate |
| Writes | Temp file + `rename`, with the target mode set before any bytes are written on macOS/Unix |

Deliberate limitations:

- The CA is **not** installed into the macOS System or Login keychain, nor into the Windows certificate store (`ROOT` or any other store). Nothing outside the launched Antigravity process trusts it.
- Only the launched child process receives `SSL_CERT_FILE=<config dir>/certs/ca-bundle.pem`. Opening Antigravity from the Dock (macOS) or Start Menu / desktop shortcut (Windows) afterwards sees the stock trust store and the stock endpoints.
- Because the bundle also contains the system roots, the child can still validate real Google endpoints while trusting the loopback leaf.
- Platform verifier caveat: Go's native `crypto/x509` verifier on macOS and Windows delegates to the OS trust store and ignores `SSL_CERT_FILE`. The gateway therefore builds its own outbound client config by appending the PEMs from `SSL_CERT_FILE` and `CURL_CA_BUNDLE` to `x509.SystemCertPool()` (`tlsdual.ClientTLSConfigFromEnv`). Without that, a CA supplied only through `SSL_CERT_FILE` — for example a corporate TLS-inspection root — would be ignored, and outbound calls through that proxy would fail.
- A local attacker who can read `ca.key` can impersonate the loopback endpoint. Mode `0600` in a `0700` directory on macOS/Unix — and Windows user-profile NTFS ACLs on `%APPDATA%\deepseek-agy` — limit that to the same user, which is the threat model above.

## 5. Credential handling

| Rule | Implementation |
|---|---|
| Only one credential | `DEEPSEEK_API_KEY`, from the environment or from `credentials.json`. No Google AI Studio key, and no OAuth token is read, stored, logged, or exported |
| Hidden terminal prompt | `auth login` suppresses echo when reading from a terminal (`stty -echo` on macOS/Unix in `cmd/deepseek-agy/auth_unix.go`; Win32 Console API `GetConsoleMode`/`SetConsoleMode` clearing `ENABLE_ECHO_INPUT` on Windows in `cmd/deepseek-agy/auth_windows.go`) |
| Secrets never print | `config.SecretString` returns `[REDACTED]` from `String`, `GoString`, and `MarshalJSON`, and `Config.String()`/`GoString()` print `api_key=[REDACTED]` (`internal/config/secret.go`, `internal/config/config.go`) |
| Secrets never echo in errors | `config.RedactSecrets` replaces every non-empty secret occurrence, longest first, so a short prefix cannot partially mask a longer token. It is applied to translation errors, upstream errors, and CLI failure messages |
| Secrets never reach Antigravity | `BuildAntigravityEnv` unconditionally drops `DEEPSEEK_API_KEY` from the child environment (`cmd/deepseek-agy/launch.go`). On Windows, env var names are matched case-insensitively (`DEEPSEEK_API_KEY`, `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `SSL_CERT_FILE`, `GEMINI_API_KEY`), so variants like `deepseek_api_key` are always stripped and case-duplicate variables are never emitted |
| Real Gemini keys are preserved | `GEMINI_API_KEY` is only set to the placeholder `deepseek-agy-local` when it is unset or empty; a user's real key is passed through untouched |
| Upstream auth is request-scoped | The inbound `Authorization` header is forwarded in memory on passthrough requests. It is never cached, persisted, or logged |
| No prompt logging | The gateway writes no request or response bodies to disk |

### 5.1 Stored credentials at rest

`deepseek-agy auth login` can persist the key so that `serve`, `launch`, `doctor`, and `smoke` work without exporting `DEEPSEEK_API_KEY` in every shell.

| Property | Implementation |
|---|---|
| Location | `<ConfigDir>/credentials.json`; `ConfigDir` is `DEEPSEEK_AGY_CONFIG_DIR` or `os.UserConfigDir()` + `deepseek-agy` (`~/Library/Application Support/deepseek-agy` on macOS; `%APPDATA%\deepseek-agy` on Windows) |
| File mode / ACLs | On macOS/Unix: `0600` (`internal/config/store.go` `credentialsFileMode`); `config.json` is `0644` and contains no secret. On Windows: POSIX mode bits are advisory (`os.Stat` reports `0666`/`0777`), and Windows user-profile NTFS ACLs govern `%APPDATA%\deepseek-agy` |
| Write ordering | Temp file → `fsync` → `rename`, with the mode applied **before** any secret bytes are written on macOS/Unix, so the key is never briefly readable by other users |
| Directory mode | Created `0700` when absent on macOS/Unix. An existing directory is deliberately not re-`chmod`ed, because `DEEPSEEK_AGY_CONFIG_DIR` may point at a shared directory; on Unix the file mode is the guarantee, and on Windows NTFS ACLs govern the directory |
| Read guard | On macOS/Unix, a credentials file with any group or other permission bit set is refused with `ErrInsecureCredentialsPerms` before the key is read, and the error names the path and the `chmod 600` fix. On Windows, POSIX mode-bit checks are skipped because POSIX mode bits do not reflect NTFS ACLs |
| Precedence | A non-empty `DEEPSEEK_API_KEY` overrides the stored key and is reported as `keySource: "env"`; the stored key reports `keySource: "file"` |
| Deletion | `auth logout` removes the file (idempotent) and warns if the shell still exports a key |
| Limits | Only POSIX permission bits are inspected on macOS/Unix. NTFS/macOS ACL inspection, FileVault/BitLocker encryption, and backups are out of scope |

## 6. Request-scoped resource limits

| Limit | Value | Where |
|---|---|---|
| DeepSeek request body | 48 MiB, enforced with `http.MaxBytesReader` → `413` | `internal/config/config.go`, `internal/server/handlers.go` |
| CloudCode buffered retry body | 64 MiB; larger bodies stream to the primary upstream instead of being buffered | `internal/passthrough/passthrough.go` |
| Augmented response decode | 32 MiB; over-size responses are relayed raw | `internal/passthrough/passthrough.go` |
| Single image | 32 MiB after strict base64 validation | `internal/translate/request.go` |
| Images per request | 600 | `internal/translate/request.go` |
| DeepSeek base URL | Must be `https://api.deepseek.com` or a loopback test endpoint; userinfo is rejected | `internal/config/config.go` |
| Redirects | Never followed, so a compromised upstream cannot redirect a credentialed request | `internal/passthrough/passthrough.go` |
| Idle streams | 12-minute watchdog, reset by every received chunk or `: keep-alive` comment | `internal/deepseek/client.go` |

## 7. Hard anti-goals

These are prohibitions in the design, not toggles. Each is enforced by code shape and, where possible, by a test.

| Prohibition | Why | Where |
|---|---|---|
| Never inject `gemini-pro-orchestrator` | Would grant entitlement the account does not have | `internal/catalog/catalog.go` (`InjectAvailableModels` never adds it) |
| Never synthesize an `orchestrator-model-roles` flag | Same reason, at the experiment layer | `InjectExperiments` / `InjectAICodeConfig` return the original bytes when the flag is absent |
| Never read, store, or log Google OAuth tokens | Unnecessary access to the user's Google identity | No token code exists; headers are forwarded only |
| Never put a foreign blob in `Part.thoughtSignature` | Google rejects foreign signatures with `INVALID_THOUGHT_SIGNATURE`; the documented base64 bypass sentinel is the only value emitted | `internal/gemini/types.go` `PlaceholderThoughtSignature`, `internal/translate/response.go` |
| Never mutate native request or response bytes | Prompt caches and thought-signature validation depend on byte identity | `internal/passthrough/passthrough.go` |
| Never patch Antigravity, shell profiles, `LaunchAgents`, Windows Registry/`PATH`, Keychain, or Windows cert store | Keeps code signatures and auto-updates valid; leaves no host residue | `cmd/deepseek-agy/launch.go`, `scripts/install.ps1`; the launcher only prints an optional scrub snippet (`~/.zshrc` on macOS/Unix, PowerShell `$PROFILE` on Windows), and `install.ps1` only prints a manual `PATH` command |
| Never force-kill Antigravity on `--restart` | Preserves unsaved editor state and clean shutdown; uses graceful `osascript` (macOS) or `WM_CLOSE` (Windows), never `SIGKILL`, `TerminateProcess`, or `taskkill /F` | `cmd/deepseek-agy/platform_unix.go`, `cmd/deepseek-agy/platform_windows.go` |
| Never report a mid-stream failure as a clean `STOP` | A truncated answer would look successful | `internal/translate/response.go`, `internal/gemini/stream.go` |

## 8. Undocumented internal interface caveat

Several behaviours the gateway depends on are **not public Google APIs**:

- `CLOUD_CODE_URL`, `AICODE_ENDPOINT_URL`, `GOOGLE_GEMINI_BASE_URL`
- `/v1internal:fetchAvailableModels`, `/v1internal:listExperiments`, `/v1alpha:fetchConfig`
- `MODEL_PLACEHOLDER_M334` … `M365` and the `groupedModels` / `agentModelSorts` catalog shapes
- `ANTIGRAVITY_RESOLVING_ENVIRONMENT`

They are observed behaviour of Antigravity Desktop 2.0, not a contract Google publishes. Two consequences follow:

1. A desktop app update may change them without notice. Re-run `deepseek-agy doctor` and `deepseek-agy smoke` after every update, and re-verify the model picker.
2. Because the interface is undocumented, the gateway treats it defensively: catalog augmentation fails open (original bytes are returned) when the payload shape is not recognised, and no entitlement is ever invented to compensate for a missing field.

## 9. Residual risks

Honest enumeration of what remains:

- **Loopback is not a perimeter.** Any process running as the user can call the gateway without authentication, including one that omits browser headers.
- **`BrowserGuard` is CSRF/DNS-rebinding defence, not authorisation.** There is no API token, no per-request signature, and no user identity.
- **Environment variables are readable** by same-user processes and are inherited by Antigravity's integrated terminals (`CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `SSL_CERT_FILE`, and the placeholder `GEMINI_API_KEY`). `DEEPSEEK_API_KEY` is stripped (case-insensitively on Windows), but the routing variables are not. The launcher prints an optional shell snippet (`~/.zshrc` on macOS/Unix, PowerShell `$PROFILE` on Windows) to scrub them in interactive shells; it does not edit any file.
- **Prompt content leaves the machine** to `api.deepseek.com` for every translated request. This is inherent to the feature, and the gateway adds no additional retention.
- **The local CA is trusted by the launched child process.** Any code running inside that process could use the loopback endpoint; it cannot use the CA to intercept Google traffic, because the CA is not installed system-wide and the leaf is valid only for loopback names.
- **No rate limiting or quota accounting** beyond what DeepSeek enforces upstream. A local script can spend the account balance.
- **No audit log.** By design, because logging prompts would create a new data-at-rest problem.
- **The API key can be stored on disk.** On macOS/Unix, `credentials.json` is `0600` in a `0700` directory when the gateway creates it (and an existing config directory is not tightened); on Windows, `%APPDATA%\deepseek-agy\credentials.json` relies on the user's Windows profile NTFS ACLs (POSIX mode bits are advisory). In both cases, any process running as the same user can read it. `deepseek-agy auth logout` removes it; setting `DEEPSEEK_API_KEY` and skipping `auth login` keeps the key out of the filesystem entirely. Filesystem ACLs and backup copies are not inspected.
