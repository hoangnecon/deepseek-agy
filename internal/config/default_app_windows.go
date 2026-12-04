//go:build windows

package config

import (
	"os"
	"path/filepath"
	"strings"
)

// DefaultAppPathForEnv returns the default Antigravity executable path on Windows.
// It checks standard installation locations in priority order using getenv (falling
// back to os.Getenv when nil) and returns the first existing executable on disk.
// If none exist yet, it returns %LOCALAPPDATA%\Programs\antigravity\Antigravity.exe
// (or falls back to os.UserHomeDir(), else "Antigravity.exe").
func DefaultAppPathForEnv(getenv func(string) string) string {
	return defaultAppPathForEnv(getenv, os.UserHomeDir, os.Stat)
}

func defaultAppPathForEnv(
	getenv func(string) string,
	userHomeDir func() (string, error),
	stat func(string) (os.FileInfo, error),
) string {
	if getenv == nil {
		getenv = os.Getenv
	}

	localAppData := lookupFirstNonEmptyEnv(getenv, "LOCALAPPDATA", "LocalAppData")
	programFiles := lookupFirstNonEmptyEnv(getenv, "ProgramFiles", "PROGRAMFILES")

	var candidates []string
	if localAppData != "" {
		candidates = append(candidates,
			filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe"),
			filepath.Join(localAppData, "Programs", "Antigravity", "Antigravity.exe"),
		)
	}
	if programFiles != "" {
		candidates = append(candidates,
			filepath.Join(programFiles, "Antigravity", "Antigravity.exe"),
			filepath.Join(programFiles, "Antigravity 2", "Antigravity.exe"),
		)
	}

	for _, candidate := range candidates {
		if info, err := stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}

	if localAppData != "" {
		return filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
	}
	if userHomeDir != nil {
		if home, err := userHomeDir(); err == nil {
			if trimmed := strings.TrimSpace(home); trimmed != "" {
				return filepath.Join(trimmed, "AppData", "Local", "Programs", "antigravity", "Antigravity.exe")
			}
		}
	}
	return "Antigravity.exe"
}

func lookupFirstNonEmptyEnv(getenv func(string) string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
	}
	return ""
}
