# Changelog

Release notes for `deepseek-agy`. Versions follow [semantic
versioning](https://semver.org/spec/v2.0.0.html).

## 0.2.0 (2026-12-05)

### Added

- Windows support alongside macOS. System roots are read from the Windows
  `ROOT` certificate store through `crypt32.dll` and never installed into it,
  config and credentials live in `%APPDATA%\deepseek-agy` under profile ACLs,
  and `Antigravity.exe` is auto-detected in five common install locations.
- Windows launcher integration in `platform_windows.go`: app path resolution,
  running-instance detection with `kernel32.dll` Toolhelp32 plus
  `QueryFullProcessImageNameW`, and a graceful quit through `user32.dll`
  `EnumWindows` and `PostMessageW(WM_CLOSE)`.
- Windows console handling. `auth login` hides input with `GetConsoleMode` and
  `SetConsoleMode` (clearing `ENABLE_ECHO_INPUT`) and restores it on every exit
  path. Env scrubbing and `DEEPSEEK_API_KEY` removal are case-insensitive.
- Windows tooling: `scripts/install.ps1` (`-Prefix`, `-NoBuild`, `-Uninstall`),
  `scripts/launch-agy.ps1`, `scripts/launch-agy.cmd`, and a `build-windows` make
  target. None of them touch `$PROFILE`, the registry or `PATH`.
- DeepSeek logo in the model picker. The whale SVG is embedded in the binary
  (`//go:embed`, base64 data URI) and returned as `ModelDetails.iconDetails`
  (`uri` and `darkUri`), so `deepseek-flash` and `deepseek-v4-pro` show DeepSeek
  branding in Antigravity's own picker. Builds of Antigravity without
  `iconDetails` simply show no icon.
- `CHANGELOG.md`, a README section for prebuilt binaries, and Windows details
  across `README.md`, `docs/README.md`, `docs/architecture.md` and
  `docs/security.md`.

### Changed

- Credential and config writes retry with backoff on Windows sharing and
  locking violations (`ERROR_ACCESS_DENIED`, `ERROR_SHARING_VIOLATION`,
  `ERROR_LOCK_VIOLATION`) and clear a stray read-only attribute, so concurrent
  saves no longer fail.
- Permission checks are POSIX only. On Windows the profile ACLs apply instead
  of `chmod`.
- Platform code is split behind build tags (`*_windows.go` / `*_unix.go`,
  `default_app_windows.go` / `default_app_other.go`); shared logic stays
  platform-neutral.

### Still true

- Only the Go standard library is used; `go.mod` has no `require` lines.
- The listener is loopback only, and native Google and Claude traffic passes
  through unchanged.
- Nothing is patched in the Antigravity bundle, shell profiles, `LaunchAgents`,
  the registry, `PATH`, the macOS Keychain or the Windows certificate store.
- No Orchestrator entitlement synthesis, and no secrets in command output.

## 0.1.0 (2026-12-04)

First release. One Go binary that exposes `deepseek-flash` (and opt-in
`deepseek-v4-pro`) inside Antigravity Desktop 2.0, with Gemini protocol
translation, streaming, tool calls, reasoning replay, a local CA, and the
`auth`, `config`, `launch`, `serve`, `doctor`, `smoke` and `version` commands.

[0.2.0]: https://github.com/hoangnecon/deepseek-agy/compare/v0.1.0...v0.2.0
