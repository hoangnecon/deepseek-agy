package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

const defaultAntigravityAppPath = config.DefaultAppPath

// appQuitTimeout bounds how long a graceful Antigravity quit may take before launch gives
// up and asks the user to quit manually. Quitting is always graceful: no signal is sent.
const (
	appQuitTimeout      = 10 * time.Second
	appQuitPollInterval = 100 * time.Millisecond
)

// HealthzPayload models the gateway identity payload returned by GET /healthz.
type HealthzPayload struct {
	OK       bool   `json:"ok"`
	Service  string `json:"service"`
	CABundle string `json:"caBundle"`
}

// LaunchOptions holds CLI launch settings for starting Antigravity 2.app with the gateway.
type LaunchOptions struct {
	Host      string
	Port      int
	AppPath   string
	EnablePro bool
	NoFast    bool
	// Restart requests a graceful quit of an already running Antigravity before launching.
	Restart bool
}

// LaunchDeps provides injectable process/gateway lifecycle hooks for RunLaunch tests.
type LaunchDeps struct {
	IsRunning    func(appExe string) (bool, error)
	StartGateway func(ctx context.Context, cfg config.Config) (stop func(), err error)
	StartApp     func(ctx context.Context, appExe string, env []string) error
	// QuitApp requests a graceful app quit. It must never send SIGKILL.
	QuitApp func(ctx context.Context, appExe string) error
	// AppExitTimeout overrides how long to wait for the app to exit after a quit request.
	AppExitTimeout time.Duration
	Stdout         io.Writer
	BaseEnv        []string
}

// CheckHealthz probes baseURL/healthz. When no listener answers on the port, it returns
// (false, nil). When a listener responds with wrong service identity or mismatched
// caBundle, it returns a descriptive fail-fast error.
func CheckHealthz(ctx context.Context, client *http.Client, baseURL, expectedCABundle string) (bool, error) {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	target := strings.TrimRight(baseURL, "/") + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			return false, nil
		}
		return false, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("gateway at %s returned HTTP %d on /healthz", baseURL, resp.StatusCode)
	}

	var payload HealthzPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return false, fmt.Errorf("decode /healthz at %s: %w", baseURL, err)
	}
	if !payload.OK || payload.Service != "deepseek-agy" {
		return false, fmt.Errorf("port %s is in use by %q (expected service \"deepseek-agy\")", baseURL, payload.Service)
	}

	if strings.TrimSpace(expectedCABundle) != "" {
		wantPath := normalizePathForCompare(expectedCABundle)
		gotPath := normalizePathForCompare(payload.CABundle)
		if gotPath != wantPath {
			return false, fmt.Errorf("existing gateway at %s uses caBundle %q (expected %q)", baseURL, payload.CABundle, expectedCABundle)
		}
	}
	return true, nil
}

// BuildAntigravityEnv builds Antigravity's child environment: sets gateway base URLs and
// SSL_CERT_FILE, preserves any non-empty real GEMINI_API_KEY (or sets deepseek-agy-local),
// and explicitly strips DEEPSEEK_API_KEY so Electron/extensions/terminals never inherit it.
func BuildAntigravityEnv(baseEnv []string, baseURL, caBundle string) []string {
	out := make([]string, 0, len(baseEnv)+6)
	hasRealGeminiKey := false

	for _, entry := range baseEnv {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "DEEPSEEK_API_KEY",
			"CLOUD_CODE_URL",
			"GOOGLE_GEMINI_BASE_URL",
			"AICODE_ENDPOINT_URL",
			"SSL_CERT_FILE":
			continue
		case "GEMINI_API_KEY":
			if strings.TrimSpace(val) == "" {
				continue
			}
			hasRealGeminiKey = true
			out = append(out, entry)
		default:
			out = append(out, entry)
		}
	}

	out = append(out,
		"CLOUD_CODE_URL="+baseURL,
		"GOOGLE_GEMINI_BASE_URL="+baseURL,
		"AICODE_ENDPOINT_URL="+baseURL,
		"SSL_CERT_FILE="+caBundle,
	)
	if !hasRealGeminiKey {
		out = append(out, "GEMINI_API_KEY="+config.PlaceholderGeminiAPIKey)
	}
	return out
}

// IsAntigravityRunning reports whether Antigravity Desktop 2.app is already running.
func IsAntigravityRunning(appExe string) (bool, error) {
	out, err := exec.Command("ps", "-eo", "pid=,command=").Output()
	if err != nil {
		return false, fmt.Errorf("check running Antigravity process: %w", err)
	}
	selfPID := os.Getpid()
	parentPID := os.Getppid()
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.SplitN(trimmed, " ", 2)
		if len(fields) != 2 {
			continue
		}
		pid, pErr := strconv.Atoi(strings.TrimSpace(fields[0]))
		if pErr == nil && (pid == selfPID || pid == parentPID) {
			continue
		}
		cmdLine := strings.TrimSpace(fields[1])
		if strings.HasPrefix(cmdLine, appExe) && (len(cmdLine) == len(appExe) || cmdLine[len(appExe)] == ' ') {
			return true, nil
		}
	}
	return false, nil
}

// RunLaunch coordinates pre-flight single-instance checks, gateway startup/reuse,
// secret-scrubbed environment injection, and Antigravity Desktop execution.
func RunLaunch(ctx context.Context, opts LaunchOptions, cfg config.Config, deps LaunchDeps) error {
	if strings.TrimSpace(opts.AppPath) == "" {
		opts.AppPath = defaultAntigravityAppPath
	}
	appExe := filepath.Join(opts.AppPath, "Contents", "MacOS", "Antigravity")

	stdout := deps.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	isRunning := deps.IsRunning
	if isRunning == nil {
		isRunning = IsAntigravityRunning
	}

	// Validate the pure configuration before touching the filesystem or a running app: a
	// missing API key or a non-loopback host must never cost the user their running IDE.
	if err := cfg.Validate(); err != nil {
		return err
	}
	if deps.StartApp == nil {
		if _, err := os.Stat(appExe); err != nil {
			return fmt.Errorf("Antigravity executable not found at %s: %w", appExe, err)
		}
	}

	runningApp, err := isRunning(appExe)
	if err != nil {
		return err
	}
	if runningApp {
		if !opts.Restart {
			return fmt.Errorf("Antigravity appears to be running (%s); quit it with Cmd+Q or rerun as \"deepseek-agy launch --restart\", because macOS Electron single-instance drops injected gateway env vars", appExe)
		}
		if err := requestGracefulQuit(ctx, appExe, deps, isRunning, stdout); err != nil {
			return err
		}
	}

	certs, _, err := tlsdual.EnsureLocalCerts(cfg.CertsDir())
	if err != nil {
		return fmt.Errorf("ensure local certs: %w", err)
	}

	baseURL := "http://" + cfg.ListenAddr()
	client := &http.Client{Timeout: 2 * time.Second}

	gwUp, err := CheckHealthz(ctx, client, baseURL, certs.CABundle)
	if err != nil {
		return err
	}

	if !gwUp {
		startGW := deps.StartGateway
		if startGW == nil {
			startGW = func(gCtx context.Context, gCfg config.Config) (func(), error) {
				_, _, stopFn, waitCh, sErr := startGatewayServer(gCtx, gCfg, stdout)
				if sErr != nil {
					return nil, sErr
				}
				return func() {
					stopFn()
					<-waitCh
				}, nil
			}
		}
		stopGW, err := startGW(ctx, cfg)
		if err != nil {
			return fmt.Errorf("start gateway: %w", err)
		}
		defer stopGW()

		if deps.StartGateway == nil {
			if err := waitForHealthz(ctx, client, baseURL, certs.CABundle, 5*time.Second); err != nil {
				return err
			}
		}
	}

	printTerminalScrubNotice(stdout)

	baseEnv := deps.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	childEnv := BuildAntigravityEnv(baseEnv, baseURL, certs.CABundle)

	startApp := deps.StartApp
	if startApp == nil {
		startApp = func(aCtx context.Context, exe string, env []string) error {
			cmd := exec.CommandContext(aCtx, exe)
			cmd.Env = env
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		}
	}
	return startApp(ctx, appExe, childEnv)
}

// requestGracefulQuit asks Antigravity to quit, waits for the process to disappear, and
// reports a manual-quit instruction if it does not. It never escalates to a signal.
func requestGracefulQuit(
	ctx context.Context,
	appExe string,
	deps LaunchDeps,
	isRunning func(string) (bool, error),
	stdout io.Writer,
) error {
	timeout := deps.AppExitTimeout
	if timeout <= 0 {
		timeout = appQuitTimeout
	}
	// One budget bounds the AppleScript request and the wait for exit: osascript blocks for
	// as long as the app keeps an unsaved-work dialog open, so an unbounded call could hang
	// `launch --restart` indefinitely.
	quitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	quitApp := deps.QuitApp
	if quitApp == nil {
		quitApp = quitAntigravity
	}
	fmt.Fprintln(stdout, "Antigravity is running; requesting a graceful quit (osascript)...")
	if err := quitApp(quitCtx, appExe); err != nil {
		// A quit request that ran out of budget is a timeout, not a launch failure to debug.
		if ctx.Err() == nil && errors.Is(quitCtx.Err(), context.DeadlineExceeded) {
			return appQuitTimeoutError(timeout)
		}
		return fmt.Errorf("request graceful quit: %w", err)
	}
	if err := waitForAppExit(quitCtx, isRunning, appExe, timeout); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Antigravity exited; relaunching it with the gateway environment.")
	return nil
}

// appQuitTimeoutError tells the user how to finish the job by hand, because a graceful quit
// the process did not complete must never be escalated to SIGKILL.
func appQuitTimeoutError(timeout time.Duration) error {
	return fmt.Errorf("Antigravity did not exit within %s; quit it manually with Cmd+Q and rerun \"deepseek-agy launch\"", timeout)
}

// quitAntigravity tells macOS to quit the app gracefully through AppleScript. Unlike a
// signal, this lets Antigravity flush state and prompt about unsaved work.
func quitAntigravity(ctx context.Context, appExe string) error {
	name := appBundleName(appExe)
	if name == "" {
		return fmt.Errorf("cannot derive the application name from %s", appExe)
	}
	script := fmt.Sprintf("tell application %s to quit", strconv.Quote(name))
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("osascript quit %q: %w (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// appBundleName derives "Antigravity 2" from
// "/Applications/Antigravity 2.app/Contents/MacOS/Antigravity".
func appBundleName(appExe string) string {
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(appExe)))
	name := filepath.Base(bundle)
	if !strings.HasSuffix(name, ".app") {
		return ""
	}
	return strings.TrimSuffix(name, ".app")
}

// waitForAppExit polls isRunning until the app is gone or the shared quit budget expires.
func waitForAppExit(ctx context.Context, isRunning func(string) (bool, error), appExe string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	for {
		running, err := isRunning(appExe)
		if err != nil {
			return err
		}
		if !running {
			return nil
		}
		if time.Now().After(deadline) {
			return appQuitTimeoutError(timeout)
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return appQuitTimeoutError(timeout)
			}
			return ctx.Err()
		case <-time.After(appQuitPollInterval):
		}
	}
}

func waitForHealthz(ctx context.Context, client *http.Client, baseURL, caBundle string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ok, err := CheckHealthz(ctx, client, baseURL, caBundle)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("gateway at %s did not become healthy within %s", baseURL, timeout)
}

func normalizePathForCompare(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return resolved
	}
	return filepath.Clean(trimmed)
}

func printTerminalScrubNotice(w io.Writer) {
	fmt.Fprintln(w, "Note: integrated terminals inherit CLOUD_CODE_URL/GOOGLE_GEMINI_BASE_URL/AICODE_ENDPOINT_URL/SSL_CERT_FILE (DEEPSEEK_API_KEY is stripped). Optional ~/.zshrc scrub snippet:")
	fmt.Fprintln(w, `  if [ -n "$CLOUD_CODE_URL" ] && [ -z "$ANTIGRAVITY_RESOLVING_ENVIRONMENT" ]; then`)
	fmt.Fprintln(w, `    unset CLOUD_CODE_URL GOOGLE_GEMINI_BASE_URL AICODE_ENDPOINT_URL SSL_CERT_FILE`)
	fmt.Fprintln(w, `    [ "$GEMINI_API_KEY" = "deepseek-agy-local" ] && unset GEMINI_API_KEY`)
	fmt.Fprintln(w, `  fi`)
}
