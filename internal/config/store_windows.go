//go:build windows

package config

import (
	"errors"
	"math/rand/v2"
	"os"
	"syscall"
	"time"
)

const (
	// Win32 error codes returned on Windows NTFS during transient concurrent
	// rename/open/delete races or brief antivirus/indexer scans.
	errSharingViolation syscall.Errno = 32 // ERROR_SHARING_VIOLATION
	errLockViolation    syscall.Errno = 33 // ERROR_LOCK_VIOLATION
)

func isTransientWindowsFileErr(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.ERROR_ACCESS_DENIED ||
		errno == errSharingViolation ||
		errno == errLockViolation
}

func windowsRetryDelay(attempt int) time.Duration {
	base := time.Duration(attempt+1) * 2 * time.Millisecond
	if base > 20*time.Millisecond {
		base = 20 * time.Millisecond
	}
	return base + time.Duration(rand.Int64N(int64(base)))
}

// openStoreFile opens path on Windows, retrying briefly on transient NTFS
// sharing or delete-pending conflicts while a concurrent writer replaces path.
func openStoreFile(path string) (*os.File, error) {
	const maxAttempts = 12
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		f, openErr := os.Open(path)
		if openErr == nil {
			return f, nil
		}
		err = openErr
		if !isTransientWindowsFileErr(err) {
			return nil, err
		}
		time.Sleep(windowsRetryDelay(attempt))
	}
	return nil, err
}

// replaceFile atomically moves src over dst on Windows. Concurrent MoveFileExW
// calls replacing the same target path on NTFS can transiently fail with
// ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION, so replaceFile retries with
// jittered backoff. If dst is an existing read-only regular file, its read-only
// attribute is cleared once so replacement matches POSIX rename semantics.
func replaceFile(src, dst string) error {
	const maxAttempts = 25
	var err error
	clearedRO := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = os.Rename(src, dst)
		if err == nil {
			return nil
		}
		if !isTransientWindowsFileErr(err) {
			return err
		}
		if info, statErr := os.Stat(dst); statErr == nil {
			if info.IsDir() {
				return err
			}
			if !clearedRO && info.Mode().Perm()&0o200 == 0 {
				clearedRO = true
				if os.Chmod(dst, 0o600) == nil {
					continue
				}
			}
		}
		time.Sleep(windowsRetryDelay(attempt))
	}
	return err
}

// removeFile removes path on Windows, clearing a read-only attribute on regular
// files and retrying briefly on transient NTFS sharing violations.
func removeFile(path string) error {
	const maxAttempts = 12
	var err error
	clearedRO := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = os.Remove(path)
		if err == nil {
			return nil
		}
		if !isTransientWindowsFileErr(err) {
			return err
		}
		if info, statErr := os.Stat(path); statErr == nil {
			if info.IsDir() {
				return err
			}
			if !clearedRO && info.Mode().Perm()&0o200 == 0 {
				clearedRO = true
				if os.Chmod(path, 0o600) == nil {
					continue
				}
			}
		}
		time.Sleep(windowsRetryDelay(attempt))
	}
	return err
}
