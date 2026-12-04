//go:build !windows

package config

// DefaultAppPathForEnv returns the default Antigravity application path on non-Windows platforms.
func DefaultAppPathForEnv(_ func(string) string) string {
	return DefaultAppPath
}
