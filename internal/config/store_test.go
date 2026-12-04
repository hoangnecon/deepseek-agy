package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// writeFileWithMode writes data and forces the resulting permission bits so tests
// do not depend on the process umask.
func writeFileWithMode(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatalf("os.WriteFile(%q): %v", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("os.Chmod(%q, %04o): %v", path, mode, err)
	}
}

func mustFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("os.Stat(%q): %v", path, err)
	}
	if runtime.GOOS == "windows" {
		// Windows enforces access through NTFS ACLs; POSIX permission bits are advisory there.
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %04o, want %04o", filepath.Base(path), got, want)
	}
}

func tempFilePattern(cfgDir, name string) string {
	return filepath.Join(cfgDir, "."+name+".tmp*")
}

func TestStoreFilePaths(t *testing.T) {
	dir := filepath.Join("tmp", "cfg")
	if got, want := ConfigFilePath(dir), filepath.Join(dir, "config.json"); got != want {
		t.Fatalf("ConfigFilePath() = %q, want %q", got, want)
	}
	if got, want := CredentialsFilePath(dir), filepath.Join(dir, "credentials.json"); got != want {
		t.Fatalf("CredentialsFilePath() = %q, want %q", got, want)
	}
	if ConfigFilePath("/tmp/x") == CredentialsFilePath("/tmp/x") {
		t.Fatal("config and credentials paths must differ")
	}
}

func TestSaveAndLoadStoredConfigRoundTrip(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "deepseek-agy")
	enablePro := true
	noFast := false
	sc := StoredConfig{
		Host:      "::1",
		Port:      25000,
		EnablePro: &enablePro,
		NoFast:    &noFast,
		AppPath:   "/Applications/Antigravity 2.app",
	}

	if err := SaveStoredConfig(cfgDir, sc); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}

	path := ConfigFilePath(cfgDir)
	mustFileMode(t, path, 0o644)
	mustFileMode(t, cfgDir, 0o700)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("config.json is not valid JSON: %v (%s)", err, raw)
	}
	var keys []string
	for k := range wire {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	wantKeys := []string{"app_path", "enable_pro", "host", "no_fast", "port"}
	if strings.Join(keys, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("config.json keys = %v, want %v", keys, wantKeys)
	}
	if wire["no_fast"] != false {
		t.Fatalf("no_fast = %#v, want explicit false (non-nil *bool must not be omitted)", wire["no_fast"])
	}

	loaded, ok, err := LoadStoredConfig(cfgDir)
	if err != nil {
		t.Fatalf("LoadStoredConfig: %v", err)
	}
	if !ok {
		t.Fatal("LoadStoredConfig reported missing file after save")
	}
	if loaded.Host != sc.Host || loaded.Port != sc.Port || loaded.AppPath != sc.AppPath {
		t.Fatalf("loaded = %+v, want %+v", loaded, sc)
	}
	if loaded.EnablePro == nil || !*loaded.EnablePro {
		t.Fatalf("EnablePro = %v, want pointer to true", loaded.EnablePro)
	}
	if loaded.NoFast == nil || *loaded.NoFast {
		t.Fatalf("NoFast = %v, want pointer to false", loaded.NoFast)
	}

	matches, err := filepath.Glob(tempFilePattern(cfgDir, "config.json"))
	if err != nil {
		t.Fatalf("glob temp files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("atomic write left temp files behind: %v", matches)
	}
}

func TestSaveStoredConfigOverwriteIsAtomicAndLastWriteWins(t *testing.T) {
	cfgDir := t.TempDir()
	if err := SaveStoredConfig(cfgDir, StoredConfig{Host: "127.0.0.1", Port: 24181}); err != nil {
		t.Fatalf("first SaveStoredConfig: %v", err)
	}
	if err := SaveStoredConfig(cfgDir, StoredConfig{Host: "localhost", Port: 26000}); err != nil {
		t.Fatalf("second SaveStoredConfig: %v", err)
	}
	loaded, ok, err := LoadStoredConfig(cfgDir)
	if err != nil || !ok {
		t.Fatalf("LoadStoredConfig: ok=%v err=%v", ok, err)
	}
	if loaded.Host != "localhost" || loaded.Port != 26000 {
		t.Fatalf("loaded = %+v, want the second write", loaded)
	}
	if loaded.EnablePro != nil || loaded.NoFast != nil {
		t.Fatalf("omitted pointer fields must load as nil, got %+v", loaded)
	}
	mustFileMode(t, ConfigFilePath(cfgDir), 0o644)

	matches, _ := filepath.Glob(tempFilePattern(cfgDir, "config.json"))
	if len(matches) != 0 {
		t.Fatalf("overwrite left temp files behind: %v", matches)
	}
}

func TestSaveStoredConfigEmptyStructOmitsAllFields(t *testing.T) {
	cfgDir := t.TempDir()
	if err := SaveStoredConfig(cfgDir, StoredConfig{}); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}
	raw, err := os.ReadFile(ConfigFilePath(cfgDir))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != "{}" {
		t.Fatalf("zero StoredConfig JSON = %q, want {}", got)
	}
}

func TestLoadStoredConfigMissingFile(t *testing.T) {
	for _, cfgDir := range []string{
		filepath.Join(t.TempDir(), "does-not-exist"),
		t.TempDir(), // existing directory, no config.json
	} {
		loaded, ok, err := LoadStoredConfig(cfgDir)
		if err != nil {
			t.Fatalf("LoadStoredConfig(%q) error: %v", cfgDir, err)
		}
		if ok {
			t.Fatalf("LoadStoredConfig(%q) reported a file that does not exist", cfgDir)
		}
		if loaded != (StoredConfig{}) {
			t.Fatalf("LoadStoredConfig(%q) = %+v, want zero value", cfgDir, loaded)
		}
	}
}

func TestLoadStoredConfigInvalidJSONAndDirectory(t *testing.T) {
	cfgDir := t.TempDir()
	writeFileWithMode(t, ConfigFilePath(cfgDir), []byte("{\"host\": "), 0o644)
	if _, ok, err := LoadStoredConfig(cfgDir); err == nil {
		t.Fatalf("expected error for malformed config.json (ok=%v)", ok)
	} else if !strings.Contains(err.Error(), "config.json") {
		t.Fatalf("error should name config.json, got %v", err)
	}

	dirAsFile := t.TempDir()
	if err := os.MkdirAll(ConfigFilePath(dirAsFile), 0o700); err != nil {
		t.Fatalf("mkdir config.json dir: %v", err)
	}
	if _, _, err := LoadStoredConfig(dirAsFile); err == nil {
		t.Fatal("expected error when config.json is a directory")
	}
}

func TestSaveStoredAPIKeyWritesSecureFileWithTimestamp(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "nested", "deepseek-agy")
	before := time.Now().Add(-time.Minute)

	if err := SaveStoredAPIKey(cfgDir, NewSecretString("  sk-file-key-12345  ")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}

	path := CredentialsFilePath(cfgDir)
	mustFileMode(t, path, 0o600)
	mustFileMode(t, cfgDir, 0o700)

	creds, ok, err := LoadStoredCredentials(cfgDir)
	if err != nil {
		t.Fatalf("LoadStoredCredentials: %v", err)
	}
	if !ok {
		t.Fatal("LoadStoredCredentials reported missing file after save")
	}
	if creds.DeepSeekAPIKey != "sk-file-key-12345" {
		t.Fatalf("DeepSeekAPIKey = %q, want trimmed key", creds.DeepSeekAPIKey)
	}
	stamp, err := time.Parse(time.RFC3339, creds.UpdatedAt)
	if err != nil {
		t.Fatalf("UpdatedAt %q is not RFC3339: %v", creds.UpdatedAt, err)
	}
	if stamp.Before(before) || stamp.After(time.Now().Add(time.Minute)) {
		t.Fatalf("UpdatedAt %v is not close to now", stamp)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read credentials.json: %v", err)
	}
	var wire map[string]string
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("credentials.json is not a JSON object of strings: %v (%s)", err, raw)
	}
	if wire["deepseek_api_key"] != "sk-file-key-12345" || wire["updated_at"] == "" {
		t.Fatalf("credentials.json wire = %v", wire)
	}
	if _, ok := wire["DeepSeekAPIKey"]; ok {
		t.Fatalf("credentials.json must use snake_case tags, got %v", wire)
	}

	matches, _ := filepath.Glob(tempFilePattern(cfgDir, "credentials.json"))
	if len(matches) != 0 {
		t.Fatalf("atomic write left temp files behind: %v", matches)
	}
}

func TestSaveStoredAPIKeyRejectsEmptyKeyWithoutTouchingDisk(t *testing.T) {
	for _, raw := range []string{"", "   ", "\t\n ", "\r\n"} {
		cfgDir := t.TempDir()
		err := SaveStoredAPIKey(cfgDir, NewSecretString(raw))
		if err == nil {
			t.Fatalf("SaveStoredAPIKey(%q) unexpectedly succeeded", raw)
		}
		if !errors.Is(err, ErrEmptyAPIKey) {
			t.Fatalf("SaveStoredAPIKey(%q) error = %v, want ErrEmptyAPIKey", raw, err)
		}
		if _, statErr := os.Stat(CredentialsFilePath(cfgDir)); !os.IsNotExist(statErr) {
			t.Fatalf("SaveStoredAPIKey(%q) created credentials.json (stat err=%v)", raw, statErr)
		}
	}
}

func TestSaveStoredAPIKeyTightensPermissionsOfExistingFile(t *testing.T) {
	cfgDir := t.TempDir()
	writeFileWithMode(t, CredentialsFilePath(cfgDir), []byte(`{"deepseek_api_key":"sk-stale"}`), 0o644)
	mustFileMode(t, CredentialsFilePath(cfgDir), 0o644)

	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-fresh-key")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}
	mustFileMode(t, CredentialsFilePath(cfgDir), 0o600)

	creds, ok, err := LoadStoredCredentials(cfgDir)
	if err != nil || !ok {
		t.Fatalf("LoadStoredCredentials: ok=%v err=%v", ok, err)
	}
	if creds.DeepSeekAPIKey != "sk-fresh-key" {
		t.Fatalf("DeepSeekAPIKey = %q, want sk-fresh-key", creds.DeepSeekAPIKey)
	}
}

func TestLoadStoredCredentialsMissingFile(t *testing.T) {
	for _, cfgDir := range []string{filepath.Join(t.TempDir(), "missing"), t.TempDir()} {
		creds, ok, err := LoadStoredCredentials(cfgDir)
		if err != nil {
			t.Fatalf("LoadStoredCredentials(%q) error: %v", cfgDir, err)
		}
		if ok || creds != (StoredCredentials{}) {
			t.Fatalf("LoadStoredCredentials(%q) = (%+v, %v), want zero and false", cfgDir, creds, ok)
		}
	}
}

func TestLoadStoredCredentialsRefusesInsecurePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	const secret = "sk-insecure-perm-key-42"
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o660, 0o666, 0o664} {
		cfgDir := t.TempDir()
		payload := `{"deepseek_api_key":"` + secret + `","updated_at":"2026-01-01T00:00:00Z"}`
		writeFileWithMode(t, CredentialsFilePath(cfgDir), []byte(payload), mode)

		creds, ok, err := LoadStoredCredentials(cfgDir)
		if err == nil {
			t.Fatalf("mode %04o: expected refusal to read a group/world-accessible credentials.json", mode)
		}
		if !errors.Is(err, ErrInsecureCredentialsPerms) {
			t.Fatalf("mode %04o: error = %v, want ErrInsecureCredentialsPerms", mode, err)
		}
		if ok {
			t.Fatalf("mode %04o: ok = true alongside an error", mode)
		}
		if creds != (StoredCredentials{}) {
			t.Fatalf("mode %04o: credentials returned despite refusal: %+v", mode, creds)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("mode %04o: error leaked the API key: %v", mode, err)
		}
		if !strings.Contains(err.Error(), "chmod 600") {
			t.Fatalf("mode %04o: error should suggest chmod 600, got: %v", mode, err)
		}
	}
}

func TestLoadStoredCredentialsAcceptsOwnerOnlyModes(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o400} {
		cfgDir := t.TempDir()
		payload := `{"deepseek_api_key":"sk-owner-only","updated_at":"2026-01-01T00:00:00Z"}`
		writeFileWithMode(t, CredentialsFilePath(cfgDir), []byte(payload), mode)

		creds, ok, err := LoadStoredCredentials(cfgDir)
		if err != nil {
			t.Fatalf("mode %04o: unexpected error: %v", mode, err)
		}
		if !ok || creds.DeepSeekAPIKey != "sk-owner-only" || creds.UpdatedAt != "2026-01-01T00:00:00Z" {
			t.Fatalf("mode %04o: got (%+v, %v)", mode, creds, ok)
		}
	}
}

func TestLoadStoredCredentialsInvalidJSON(t *testing.T) {
	cfgDir := t.TempDir()
	writeFileWithMode(t, CredentialsFilePath(cfgDir), []byte("not-json"), 0o600)
	_, ok, err := LoadStoredCredentials(cfgDir)
	if err == nil {
		t.Fatalf("expected error for malformed credentials.json (ok=%v)", ok)
	}
	if !strings.Contains(err.Error(), "credentials.json") {
		t.Fatalf("error should name credentials.json, got %v", err)
	}
}

func TestDeleteStoredAPIKey(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "deepseek-agy")

	removed, err := DeleteStoredAPIKey(cfgDir)
	if err != nil {
		t.Fatalf("DeleteStoredAPIKey on missing dir: %v", err)
	}
	if removed {
		t.Fatal("DeleteStoredAPIKey reported removal of a nonexistent file")
	}

	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-delete-me")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}
	removed, err = DeleteStoredAPIKey(cfgDir)
	if err != nil {
		t.Fatalf("DeleteStoredAPIKey: %v", err)
	}
	if !removed {
		t.Fatal("DeleteStoredAPIKey did not report removal")
	}
	if _, statErr := os.Stat(CredentialsFilePath(cfgDir)); !os.IsNotExist(statErr) {
		t.Fatalf("credentials.json still present after delete (stat err=%v)", statErr)
	}

	removed, err = DeleteStoredAPIKey(cfgDir)
	if err != nil || removed {
		t.Fatalf("second DeleteStoredAPIKey = (%v, %v), want (false, nil)", removed, err)
	}
}

func TestSaveStoredAPIKeyErrorsDoNotLeakSecret(t *testing.T) {
	const secret = "sk-leak-canary-8675309"
	// A regular file where the directory is expected forces a MkdirAll failure.
	parent := t.TempDir()
	cfgDir := filepath.Join(parent, "blocked")
	writeFileWithMode(t, cfgDir, []byte("not a directory"), 0o644)

	err := SaveStoredAPIKey(cfgDir, NewSecretString(secret))
	if err == nil {
		t.Fatal("expected SaveStoredAPIKey to fail when the config dir is a file")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("SaveStoredAPIKey error leaked the API key: %v", err)
	}
}

func TestSaveStoredConfigLeavesExistingDirectoryModeAlone(t *testing.T) {
	// DEEPSEEK_AGY_CONFIG_DIR may point at a shared directory; saving state must not change
	// the permissions of a directory this package did not create.
	cfgDir := t.TempDir()
	if err := os.Chmod(cfgDir, 0o755); err != nil {
		t.Fatalf("chmod cfgDir: %v", err)
	}
	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-shared-dir-key")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}
	mustFileMode(t, cfgDir, 0o755)
	mustFileMode(t, CredentialsFilePath(cfgDir), 0o600)
}

func TestParallelSavesLeaveValidCredentials(t *testing.T) {
	cfgDir := t.TempDir()
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			done <- SaveStoredConfig(cfgDir, StoredConfig{Port: 24000 + i})
		}(i)
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatalf("concurrent SaveStoredConfig: %v", err)
		}
	}
	loaded, ok, err := LoadStoredConfig(cfgDir)
	if err != nil || !ok {
		t.Fatalf("LoadStoredConfig after concurrent writes: ok=%v err=%v", ok, err)
	}
	if loaded.Port < 24000 || loaded.Port > 24007 {
		t.Fatalf("Port = %d, want one of the concurrent writes", loaded.Port)
	}
	matches, _ := filepath.Glob(tempFilePattern(cfgDir, "config.json"))
	if len(matches) != 0 {
		t.Fatalf("concurrent writes left temp files behind: %v", matches)
	}
	if err := os.Remove(ConfigFilePath(cfgDir)); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}
