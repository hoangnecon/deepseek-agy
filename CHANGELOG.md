# Changelog

All notable changes to `deepseek-agy` are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[semantic versioning](https://semver.org/spec/v2.0.0.html).

## [0.2.0] — 2026-12-05

### Added

- **Native Windows support.** A second first-class platform next to macOS: TLS
  roots are read from the Windows `ROOT` certificate store via `crypt32.dll`
  (never installed into it), config and credentials live in
  `%APPDATA%\deepseek-agy` under user-profile NTFS ACLs, and the Antigravity
  path is auto-detected across five common install locations.
- **Win32 launcher integration.** `platform_windows.go` resolves the app
  executable, detects a running instance with `kernel32.dll` Toolhelp32 +
  `QueryFullProcessImageNameW`, and quits gracefully through
  `user32.dll` `EnumWindows` + `PostMessageW(WM_CLOSE)` — never
  `TerminateProcess` or `taskkill /F`.
- **Windows CLI ergonomics.** `auth login` hides input with
  `GetConsoleMode`/`SetConsoleMode` (clearing `ENABLE_ECHO_INPUT`) and restores
  it on every exit path; environment scrubbing and `DEEPSEEK_API_KEY` removal
  are case-insensitive, matching Windows env-var semantics.
- **Windows scripts and tooling.** `scripts/install.ps1` (`-Prefix`,
  `-NoBuild`, `-Uninstall`), `scripts/launch-agy.ps1`, `scripts/launch-agy.cmd`,
  and a `Makefile` with `build-windows` cross-compilation. None of them touch
  `$PROFILE`, the Registry, or `PATH`.
- **DeepSeek logo in the model picker.** The official whale SVG is embedded in
  the binary (`//go:embed`, base64 data URI) and returned as
  `ModelDetails.iconDetails` (`uri` + `darkUri`), so `deepseek-flash` and
  `deepseek-v4-pro` render with DeepSeek branding inside Antigravity's own
  picker. Platform-independent; builds of Antigravity without `iconDetails`
  simply show no icon.
- `CHANGELOG.md`, a README section for prebuilt release binaries, and Windows
  coverage across `README.md`, `docs/README.md`, `docs/architecture.md`, and
  `docs/security.md`.

### Changed

- Credential and config writes retry with backoff on Windows sharing and
  locking violations (`ERROR_ACCESS_DENIED`, `ERROR_SHARING_VIOLATION`,
  `ERROR_LOCK_VIOLATION`) and clear a stray read-only attribute, so concurrent
  saves no longer fail.
- Permission assertions are POSIX-only; the Windows path relies on profile
  ACLs rather than `chmod`.
- Platform-specific helpers are split behind build tags
  (`*_windows.go` / `*_unix.go`, `default_app_windows.go` /
  `default_app_other.go`) with the shared logic kept platform-neutral.

### Unchanged guarantees

- Zero external Go dependencies (`go.mod` has no `require` lines).
- Loopback-only binding; native Google and Claude traffic passes through byte
  for byte.
- No patching of the Antigravity bundle, shell profiles, `LaunchAgents`, the
  Registry, `PATH`, the macOS Keychain, or the Windows certificate store.
- No Orchestrator entitlement synthesis, and no secrets in command output.

## [0.1.0] — 2026-12-04

### Added

- Initial release: a single zero-dependency Go binary exposing
  `deepseek-flash` (and opt-in `deepseek-v4-pro`) inside Antigravity Desktop
  2.0, with Gemini-protocol translation, streaming, tool calls, reasoning
  replay, local CA, and `auth` / `config` / `launch` / `serve` / `doctor` /
  `smoke` / `version` commands.

[0.2.0]: https://github.com/hoangnecon/deepseek-agy/compare/v0.1.0...v0.2.0
