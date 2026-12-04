//go:build !windows

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/config"
)

const (
	appQuitShortcut        = "Cmd+Q"
	appQuitMechanism       = "osascript"
	appSingleInstanceNote  = "macOS Electron single-instance"
	appDisplayTarget       = "/Applications/Antigravity 2.app"
	appFlagDescription     = "path to Antigravity 2.app"
	restartFlagDescription = "gracefully quit a running Antigravity 2.app and relaunch it"
)

func defaultAntigravityAppPath() string {
	return config.DefaultAppPath
}

func resolveAppExecutable(appPath string) string {
	return filepath.Join(appPath, "Contents", "MacOS", "Antigravity")
}

func envKeyEqual(a, b string) bool {
	return a == b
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

func printTerminalScrubNotice(w io.Writer) {
	fmt.Fprintln(w, "Note: integrated terminals inherit CLOUD_CODE_URL/GOOGLE_GEMINI_BASE_URL/AICODE_ENDPOINT_URL/SSL_CERT_FILE (DEEPSEEK_API_KEY is stripped). Optional ~/.zshrc scrub snippet:")
	fmt.Fprintln(w, `  if [ -n "$CLOUD_CODE_URL" ] && [ -z "$ANTIGRAVITY_RESOLVING_ENVIRONMENT" ]; then`)
	fmt.Fprintln(w, `    unset CLOUD_CODE_URL GOOGLE_GEMINI_BASE_URL AICODE_ENDPOINT_URL SSL_CERT_FILE`)
	fmt.Fprintln(w, `    [ "$GEMINI_API_KEY" = "deepseek-agy-local" ] && unset GEMINI_API_KEY`)
	fmt.Fprintln(w, `  fi`)
}
