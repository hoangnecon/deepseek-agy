//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// disableEcho turns off terminal echo with stty and returns a restore function. stty reads
// the terminal mode from its own stdin, so f must be the terminal. The caller defer-restores
// echo, so a failed or interrupted read never leaves the terminal unusable.
func disableEcho(f *os.File) (func(), error) {
	off := exec.Command("stty", "-echo")
	off.Stdin = f
	if err := off.Run(); err != nil {
		return nil, fmt.Errorf("disable terminal echo: %w", err)
	}
	return func() {
		on := exec.Command("stty", "echo")
		on.Stdin = f
		_ = on.Run()
	}, nil
}

// reRaiseSignal restores the default disposition for interrupting signals and re-sends sig
// to this process, so an interrupted prompt exits like any other interrupted command.
func reRaiseSignal(sig os.Signal) {
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		return
	}
	_ = proc.Signal(sig)
}

func insecureCredentialsHint(path string) string {
	return fmt.Sprintf(`chmod 600 %q, or run "deepseek-agy auth login" to rewrite it with 0600`, path)
}

func insecureCredentialsGenericHint() string {
	return `chmod 600 the file named above, or run "deepseek-agy auth login" to rewrite it with 0600`
}

func storedCredsModeNote() string {
	return " (mode 0600)"
}

func authUsageCredsNote() string {
	return " (0600)"
}
