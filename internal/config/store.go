package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// File names and permission bits for on-disk CLI state.
const (
	// ConfigFileName is the non-secret settings file inside the config directory.
	ConfigFileName = "config.json"
	// CredentialsFileName is the secret-bearing file inside the config directory.
	CredentialsFileName = "credentials.json"

	configFileMode      = os.FileMode(0o644)
	credentialsFileMode = os.FileMode(0o600)
	privateDirMode      = os.FileMode(0o700)

	// maxStoreFileBytes bounds reads so a corrupt or hostile file cannot exhaust memory.
	maxStoreFileBytes = 1 << 20
)

// ErrEmptyAPIKey is returned when an empty or whitespace-only DeepSeek API key is saved.
// Nothing is written to disk in that case.
var ErrEmptyAPIKey = errors.New("deepseek api key must not be empty")

// ErrInsecureCredentialsPerms is returned when credentials.json is readable or writable by
// group or others. The file is refused rather than read so a leaked key cannot be used
// silently; the returned error names the remediation ("chmod 600 <path>").
var ErrInsecureCredentialsPerms = errors.New("credentials.json permissions are too open")

// StoredConfig is the persistent, non-secret CLI settings document stored in
// <config dir>/config.json. Omitted fields keep their built-in defaults, so an older
// binary can read a file written by a newer one without resetting unrelated settings.
type StoredConfig struct {
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	EnablePro *bool  `json:"enable_pro,omitempty"`
	NoFast    *bool  `json:"no_fast,omitempty"`
	AppPath   string `json:"app_path,omitempty"`
}

// StoredCredentials is the secret-bearing document stored in
// <config dir>/credentials.json with 0600 permissions.
type StoredCredentials struct {
	DeepSeekAPIKey string `json:"deepseek_api_key,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

// ConfigFilePath returns the path of the persistent settings file for cfgDir.
func ConfigFilePath(cfgDir string) string {
	return filepath.Join(cfgDir, ConfigFileName)
}

// CredentialsFilePath returns the path of the persistent credentials file for cfgDir.
func CredentialsFilePath(cfgDir string) string {
	return filepath.Join(cfgDir, CredentialsFileName)
}

// LoadStoredConfig reads <config dir>/config.json.
//
// A missing file is not an error: it returns the zero StoredConfig, false, and nil so
// callers can distinguish "never configured" from "configured to defaults". Unknown JSON
// fields are ignored for forward compatibility.
func LoadStoredConfig(cfgDir string) (StoredConfig, bool, error) {
	path := ConfigFilePath(cfgDir)
	data, exists, err := readStoreFile(path, false)
	if err != nil || !exists {
		return StoredConfig{}, exists, err
	}
	var sc StoredConfig
	if err := json.Unmarshal(data, &sc); err != nil {
		return StoredConfig{}, false, fmt.Errorf("decode config file %s: %w", path, err)
	}
	return sc, true, nil
}

// SaveStoredConfig atomically writes <config dir>/config.json with 0644 permissions. The
// config directory is created with 0700 permissions when absent; an existing directory is
// left exactly as it is.
func SaveStoredConfig(cfgDir string, sc StoredConfig) error {
	data, err := encodeStoreJSON(sc)
	if err != nil {
		return fmt.Errorf("encode config file for %s: %w", cfgDir, err)
	}
	return writeFileAtomic(ConfigFilePath(cfgDir), data, configFileMode, privateDirMode)
}

// LoadStoredCredentials reads <config dir>/credentials.json.
//
// A missing file is not an error: it returns the zero StoredCredentials, false, and nil.
// A file readable or writable by group or others is refused with
// ErrInsecureCredentialsPerms instead of being returned, because returning the key would
// legitimize an unsafe on-disk state; SaveStoredAPIKey repairs the permissions atomically.
// Permission checks inspect POSIX mode bits only, are skipped on Windows, and do not
// inspect platform ACLs, so an owner-only mode with a permissive ACL is accepted.
func LoadStoredCredentials(cfgDir string) (StoredCredentials, bool, error) {
	path := CredentialsFilePath(cfgDir)
	data, exists, err := readStoreFile(path, true)
	if err != nil || !exists {
		return StoredCredentials{}, exists, err
	}
	var sc StoredCredentials
	if err := json.Unmarshal(data, &sc); err != nil {
		return StoredCredentials{}, false, fmt.Errorf("decode credentials file %s: %w", path, err)
	}
	return sc, true, nil
}

// SaveStoredAPIKey atomically persists key as <config dir>/credentials.json with 0600
// permissions inside a 0700 config directory (created 0700 when absent; an existing
// directory is left as it is), stamping UpdatedAt with the current UTC time.
// The key is trimmed first; an empty key is rejected with ErrEmptyAPIKey and nothing is
// written. Errors never contain the key material.
func SaveStoredAPIKey(cfgDir string, key SecretString) error {
	trimmed := NewSecretString(key.Raw())
	if trimmed.IsEmpty() {
		return ErrEmptyAPIKey
	}
	creds := StoredCredentials{
		DeepSeekAPIKey: trimmed.Raw(),
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	data, err := encodeStoreJSON(creds)
	if err != nil {
		return fmt.Errorf("encode credentials file for %s: %w", cfgDir, err)
	}
	return writeFileAtomic(CredentialsFilePath(cfgDir), data, credentialsFileMode, privateDirMode)
}

// DeleteStoredAPIKey removes <config dir>/credentials.json.
// It returns false, nil when no credentials file exists.
func DeleteStoredAPIKey(cfgDir string) (bool, error) {
	path := CredentialsFilePath(cfgDir)
	if err := removeFile(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("remove credentials file %s: %w", path, err)
	}
	return true, nil
}

// readStoreFile reads a small state file, reporting a missing file as exists=false with a
// nil error. When requireOwnerOnly is set the file is refused unless only the owner can
// read or write it.
func readStoreFile(path string, requireOwnerOnly bool) ([]byte, bool, error) {
	f, err := openStoreFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, false, fmt.Errorf("%s is a directory, not a file", path)
	}
	if requireOwnerOnly {
		if perm, insecure := insecurePermGroupOrOther(info.Mode()); insecure {
			return nil, false, fmt.Errorf("%w: %s has mode %04o; run \"chmod 600 %s\" and retry", ErrInsecureCredentialsPerms, path, perm, path)
		}
	}

	data, err := io.ReadAll(io.LimitReader(f, maxStoreFileBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxStoreFileBytes {
		return nil, false, fmt.Errorf("%s exceeds %d bytes", path, maxStoreFileBytes)
	}
	return data, true, nil
}

// insecurePermGroupOrOther reports whether the permission bits allow group or other access.
func insecurePermGroupOrOther(mode os.FileMode) (os.FileMode, bool) {
	perm := mode.Perm()
	if runtime.GOOS == "windows" {
		// Windows enforces access through ACLs; POSIX permission bits are advisory there.
		return perm, false
	}
	return perm, perm&0o077 != 0
}

// encodeStoreJSON renders a state document as indented JSON terminated by a newline.
func encodeStoreJSON(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ensureDir creates dir with perm when absent and leaves an existing directory untouched.
// An existing directory is never chmodded: DEEPSEEK_AGY_CONFIG_DIR may point at a directory
// shared with other tools, and silently tightening someone else's directory would be a
// destructive side effect. The secret itself stays protected by credentials.json's 0600.
func ensureDir(dir string, perm os.FileMode) error {
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("config directory %s exists but is not a directory", dir)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stat config directory %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, perm); err != nil {
		return fmt.Errorf("create config directory %s: %w", dir, err)
	}
	if runtime.GOOS != "windows" {
		// MkdirAll is subject to the process umask; force the exact mode on the directory just created.
		if err := os.Chmod(dir, perm); err != nil {
			return fmt.Errorf("set config directory %s permissions to %04o: %w", dir, perm, err)
		}
	}
	return nil
}

// writeFileAtomic writes data to a temporary file in the destination directory with perm,
// fsyncs it, and renames it over path. A crash therefore leaves either the previous file
// or the complete new one, never a truncated file. The mode is applied before any bytes
// are written so secret material is never briefly world-readable.
func writeFileAtomic(path string, data []byte, perm, dirPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := ensureDir(dir, dirPerm); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = removeFile(tmpName)
		}
	}()

	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(perm); err != nil {
			return fmt.Errorf("set mode %04o on temp file for %s: %w", perm, path, err)
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err := replaceFile(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	committed = true
	return nil
}
