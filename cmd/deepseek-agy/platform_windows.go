//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/hoangnecon/deepseek-agy/internal/config"
)

const (
	appQuitShortcut        = "Alt+F4"
	appQuitMechanism       = "WM_CLOSE"
	appSingleInstanceNote  = "Windows Electron single-instance"
	appDisplayTarget       = "Antigravity Desktop (Antigravity.exe)"
	appFlagDescription     = "path to Antigravity.exe or its install directory"
	restartFlagDescription = "gracefully quit a running Antigravity instance and relaunch it"
)

const (
	th32csSnapProcess              = 0x00000002
	processQueryLimitedInformation = 0x1000
	wmClose                        = 0x0010
	errInvalidWindowHandle         = syscall.Errno(1400)
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot   = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW            = kernel32.NewProc("Process32FirstW")
	procProcess32NextW             = kernel32.NewProc("Process32NextW")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")

	user32                       = syscall.NewLazyDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procPostMessageW             = user32.NewProc("PostMessageW")
)

var (
	enumWindowsMu      sync.Mutex
	enumWindowsTargets map[uint32]struct{}
	enumWindowsVisible []uintptr
	enumWindowsHidden  []uintptr
	enumWindowsCbOnce  sync.Once
	enumWindowsCb      uintptr
)

func getEnumWindowsCallback() uintptr {
	enumWindowsCbOnce.Do(func() {
		enumWindowsCb = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			var pid uint32
			_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if _, ok := enumWindowsTargets[pid]; ok {
				vis, _, _ := procIsWindowVisible.Call(hwnd)
				if vis != 0 {
					enumWindowsVisible = append(enumWindowsVisible, hwnd)
				} else {
					enumWindowsHidden = append(enumWindowsHidden, hwnd)
				}
			}
			return 1 // continue enumeration
		})
	})
	return enumWindowsCb
}

func defaultAntigravityAppPath() string {
	return config.DefaultAppPathForEnv(os.Getenv)
}

func resolveAppExecutable(appPath string) string {
	trimmed := strings.TrimSpace(appPath)
	if strings.HasSuffix(strings.ToLower(trimmed), ".exe") {
		return filepath.Clean(trimmed)
	}
	return filepath.Join(trimmed, "Antigravity.exe")
}

func envKeyEqual(a, b string) bool {
	return strings.EqualFold(a, b)
}

// IsAntigravityRunning reports whether an Antigravity Desktop process matching appExe is
// currently running, using native Win32 Toolhelp32 process enumeration.
func IsAntigravityRunning(appExe string) (bool, error) {
	pids, err := findMatchingProcessIDs(appExe)
	if err != nil {
		return false, err
	}
	return len(pids) > 0, nil
}

func findMatchingProcessIDs(appExe string) ([]uint32, error) {
	target := normalizePathForCompare(appExe)
	if target == "" {
		return nil, nil
	}
	targetBase := filepath.Base(target)
	rawBase := filepath.Base(filepath.Clean(strings.TrimSpace(appExe)))

	snap, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if syscall.Handle(snap) == syscall.InvalidHandle {
		return nil, fmt.Errorf("check running Antigravity process (CreateToolhelp32Snapshot): %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	r1, _, err := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	if r1 == 0 {
		if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, fmt.Errorf("check running Antigravity process (Process32FirstW): %w", err)
	}

	selfPID := os.Getpid()
	parentPID := os.Getppid()
	var pids []uint32

	for {
		pid := entry.ProcessID
		if pid != 0 && int(pid) != selfPID && int(pid) != parentPID {
			if exePath, ok := queryProcessImagePath(pid); ok {
				cleaned := filepath.Clean(exePath)
				if strings.EqualFold(cleaned, target) {
					pids = append(pids, pid)
				} else {
					base := filepath.Base(cleaned)
					if (strings.EqualFold(base, targetBase) || strings.EqualFold(base, rawBase)) &&
						normalizePathForCompare(cleaned) == target {
						pids = append(pids, pid)
					}
				}
			}
		}

		entry.Size = uint32(unsafe.Sizeof(entry))
		r1, _, err = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
		if r1 == 0 {
			if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, fmt.Errorf("check running Antigravity process (Process32NextW): %w", err)
		}
	}
	return pids, nil
}

func queryProcessImagePath(pid uint32) (string, bool) {
	ph, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if ph == 0 {
		return "", false
	}
	defer syscall.CloseHandle(syscall.Handle(ph))

	size := uint32(1024)
	for size <= 32768 {
		buf := make([]uint16, size)
		n := size
		r1, _, err := procQueryFullProcessImageNameW.Call(
			ph,
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&n)),
		)
		if r1 != 0 {
			return syscall.UTF16ToString(buf[:n]), true
		}
		if !errors.Is(err, syscall.ERROR_INSUFFICIENT_BUFFER) {
			return "", false
		}
		size *= 2
	}
	return "", false
}

// quitAntigravity posts WM_CLOSE to top-level windows belonging strictly to processes whose
// executable path matches appExe. It never calls TerminateProcess or force-kills any process.
func quitAntigravity(ctx context.Context, appExe string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pids, err := findMatchingProcessIDs(appExe)
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return nil
	}

	targetSet := make(map[uint32]struct{}, len(pids))
	for _, pid := range pids {
		targetSet[pid] = struct{}{}
	}

	enumWindowsMu.Lock()
	enumWindowsTargets = targetSet
	enumWindowsVisible = nil
	enumWindowsHidden = nil
	r1, _, enumErr := procEnumWindows.Call(getEnumWindowsCallback(), 0)
	visible := enumWindowsVisible
	hidden := enumWindowsHidden
	enumWindowsTargets = nil
	enumWindowsVisible = nil
	enumWindowsHidden = nil
	enumWindowsMu.Unlock()

	if r1 == 0 && enumErr != nil && !errors.Is(enumErr, syscall.Errno(0)) {
		return fmt.Errorf("EnumWindows: %w", enumErr)
	}

	targets := visible
	if len(targets) == 0 {
		targets = hidden
	}
	if len(targets) == 0 {
		return nil
	}

	posted := 0
	var lastErr error
	for _, hwnd := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		r1, _, postErr := procPostMessageW.Call(hwnd, wmClose, 0, 0)
		if r1 != 0 {
			posted++
		} else if postErr != nil && !errors.Is(postErr, errInvalidWindowHandle) {
			lastErr = postErr
		}
	}
	if posted == 0 && lastErr != nil {
		return fmt.Errorf("PostMessageW(WM_CLOSE): %w", lastErr)
	}
	return nil
}

func printTerminalScrubNotice(w io.Writer) {
	fmt.Fprintln(w, "Note: integrated terminals inherit CLOUD_CODE_URL/GOOGLE_GEMINI_BASE_URL/AICODE_ENDPOINT_URL/SSL_CERT_FILE (DEEPSEEK_API_KEY is stripped). Optional PowerShell $PROFILE scrub snippet:")
	fmt.Fprintln(w, `  if ($env:CLOUD_CODE_URL -and -not $env:ANTIGRAVITY_RESOLVING_ENVIRONMENT) { Remove-Item Env:CLOUD_CODE_URL, Env:GOOGLE_GEMINI_BASE_URL, Env:AICODE_ENDPOINT_URL, Env:SSL_CERT_FILE -ErrorAction SilentlyContinue; if ($env:GEMINI_API_KEY -eq 'deepseek-agy-local') { Remove-Item Env:GEMINI_API_KEY -ErrorAction SilentlyContinue } }`)
	fmt.Fprintln(w, "  (In cmd.exe: set CLOUD_CODE_URL= & set GOOGLE_GEMINI_BASE_URL= & set AICODE_ENDPOINT_URL= & set SSL_CERT_FILE=)")
}
