//go:build windows

package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"unsafe"
)

const enableEchoInput uint32 = 0x0004

var (
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

// disableEcho clears ENABLE_ECHO_INPUT on a Windows console handle and returns a cleanup
// function that restores the original console mode.
func disableEcho(f *os.File) (func(), error) {
	handle := f.Fd()
	var origMode uint32
	r1, _, err := procGetConsoleMode.Call(handle, uintptr(unsafe.Pointer(&origMode)))
	if r1 == 0 {
		return nil, fmt.Errorf("disable terminal echo (GetConsoleMode): %w", err)
	}
	newMode := origMode &^ enableEchoInput
	r1, _, err = procSetConsoleMode.Call(handle, uintptr(newMode))
	if r1 == 0 {
		return nil, fmt.Errorf("disable terminal echo (SetConsoleMode): %w", err)
	}
	return func() {
		_, _, _ = procSetConsoleMode.Call(handle, uintptr(origMode))
	}, nil
}

// reRaiseSignal resets interrupt signal handlers and exits cleanly with status 130 after
// echo has already been restored, because proc.Signal(os.Interrupt) is unsupported on Windows.
func reRaiseSignal(_ os.Signal) {
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	os.Exit(130)
}

func insecureCredentialsHint(path string) string {
	return fmt.Sprintf(`restrict file permissions on %q, or run "deepseek-agy auth login" to rewrite it`, path)
}

func insecureCredentialsGenericHint() string {
	return `restrict permissions on the file named above, or run "deepseek-agy auth login" to rewrite it`
}

func storedCredsModeNote() string {
	return ""
}

func authUsageCredsNote() string {
	return ""
}
