//go:build windows

package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type stubFileInfo struct {
	name string
	dir  bool
}

func (s stubFileInfo) Name() string       { return s.name }
func (s stubFileInfo) Size() int64        { return 0 }
func (s stubFileInfo) Mode() fs.FileMode  { return 0o666 }
func (s stubFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubFileInfo) IsDir() bool        { return s.dir }
func (s stubFileInfo) Sys() any           { return nil }

func touchFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("stub-exe"), 0o644); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func TestDefaultAppPathForEnvCandidateDiscovery(t *testing.T) {
	t.Run("none exist falls back to primary LOCALAPPDATA candidate", func(t *testing.T) {
		localAppData := filepath.Join(t.TempDir(), "LocalAppData")
		programFiles := filepath.Join(t.TempDir(), "ProgramFiles")
		env := map[string]string{
			"LOCALAPPDATA": localAppData,
			"ProgramFiles": programFiles,
		}
		got := DefaultAppPathForEnv(func(k string) string { return env[k] })
		want := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
		if got != want {
			t.Fatalf("DefaultAppPathForEnv() = %q, want %q", got, want)
		}
	})

	t.Run("discovers candidates in priority order on disk", func(t *testing.T) {
		localAppData := filepath.Join(t.TempDir(), "LocalAppData")
		programFiles := filepath.Join(t.TempDir(), "ProgramFiles")
		env := map[string]string{
			"LOCALAPPDATA": localAppData,
			"ProgramFiles": programFiles,
		}
		getenv := func(k string) string { return env[k] }

		c1 := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
		c2 := filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe")
		c4 := filepath.Join(programFiles, "Antigravity", "Antigravity.exe")
		c5 := filepath.Join(programFiles, "Antigravity 2", "Antigravity.exe")

		touchFile(t, c5)
		if got := DefaultAppPathForEnv(getenv); got != c5 {
			t.Fatalf("with only c5: got %q, want %q", got, c5)
		}

		touchFile(t, c4)
		if got := DefaultAppPathForEnv(getenv); got != c4 {
			t.Fatalf("with c4+c5: got %q, want %q", got, c4)
		}

		touchFile(t, c2)
		if got := DefaultAppPathForEnv(getenv); got != c2 {
			t.Fatalf("with c2+c4+c5: got %q, want %q", got, c2)
		}

		touchFile(t, c1)
		if got := DefaultAppPathForEnv(getenv); got != c1 {
			t.Fatalf("with c1+c2+c4+c5: got %q, want %q", got, c1)
		}
	})

	t.Run("skips directory matching executable name", func(t *testing.T) {
		localAppData := filepath.Join(t.TempDir(), "LocalAppData")
		c1Dir := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
		c2 := filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe")
		if err := os.MkdirAll(c1Dir, 0o700); err != nil {
			t.Fatalf("mkdir c1Dir: %v", err)
		}
		touchFile(t, c2)

		got := DefaultAppPathForEnv(func(k string) string {
			if k == "LOCALAPPDATA" {
				return localAppData
			}
			return ""
		})
		if got != c2 {
			t.Fatalf("got %q, want %q when candidate 1 is a directory", got, c2)
		}
	})

	t.Run("accepts uppercase PROGRAMFILES env key", func(t *testing.T) {
		programFiles := filepath.Join(t.TempDir(), "ProgramFiles")
		c4 := filepath.Join(programFiles, "Antigravity", "Antigravity.exe")
		touchFile(t, c4)

		got := DefaultAppPathForEnv(func(k string) string {
			if k == "PROGRAMFILES" {
				return programFiles
			}
			return ""
		})
		if got != c4 {
			t.Fatalf("got %q, want %q", got, c4)
		}
	})

	t.Run("exact five-candidate priority order including case variant c3", func(t *testing.T) {
		const (
			localAppData = `C:\Users\alice\AppData\Local`
			programFiles = `C:\Program Files`
		)
		ordered := []string{
			filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe"),
			filepath.Join(localAppData, "Programs", "Antigravity", "Antigravity.exe"),
			filepath.Join(programFiles, "Antigravity", "Antigravity.exe"),
			filepath.Join(programFiles, "Antigravity 2", "Antigravity.exe"),
		}
		getenv := func(k string) string {
			switch k {
			case "LOCALAPPDATA":
				return localAppData
			case "ProgramFiles":
				return programFiles
			default:
				return ""
			}
		}

		// Enable suffixes [i:] one step at a time and ensure ordered[i] always wins.
		for i, want := range ordered {
			present := make(map[string]bool, len(ordered)-i)
			for _, p := range ordered[i:] {
				present[p] = true
			}
			stat := func(path string) (os.FileInfo, error) {
				if present[path] {
					return stubFileInfo{name: filepath.Base(path)}, nil
				}
				return nil, fs.ErrNotExist
			}
			got := defaultAppPathForEnv(getenv, os.UserHomeDir, stat)
			if got != want {
				t.Fatalf("candidate priority [%d:]: got %q, want %q", i, got, want)
			}
		}
	})
}

func TestDefaultAppPathForEnvFallbacks(t *testing.T) {
	t.Run("empty LOCALAPPDATA falls back to UserHomeDir", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			t.Skipf("os.UserHomeDir unavailable: %v", err)
		}
		got := DefaultAppPathForEnv(func(string) string { return "" })
		want := filepath.Join(home, "AppData", "Local", "Programs", "antigravity", "Antigravity.exe")
		if got != want {
			t.Fatalf("DefaultAppPathForEnv(empty) = %q, want %q", got, want)
		}
	})

	t.Run("empty LOCALAPPDATA and failing UserHomeDir falls back to Antigravity.exe", func(t *testing.T) {
		got := defaultAppPathForEnv(
			func(string) string { return "   " },
			func() (string, error) { return "", errors.New("no home") },
			func(string) (os.FileInfo, error) { return nil, fs.ErrNotExist },
		)
		if got != "Antigravity.exe" {
			t.Fatalf("got %q, want Antigravity.exe", got)
		}
	})

	t.Run("nil getenv uses process environment", func(t *testing.T) {
		localAppData := filepath.Join(t.TempDir(), "LocalAppData")
		programFiles := filepath.Join(t.TempDir(), "ProgramFiles")
		t.Setenv("LOCALAPPDATA", localAppData)
		t.Setenv("ProgramFiles", programFiles)

		c2 := filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe")
		touchFile(t, c2)

		if got := DefaultAppPathForEnv(nil); got != c2 {
			t.Fatalf("DefaultAppPathForEnv(nil) = %q, want %q", got, c2)
		}
	})
}

func TestLoadFromEnvAndLoadEffectiveWithWindowsPaths(t *testing.T) {
	localAppData := filepath.Join(t.TempDir(), "AppData", "Local")
	cfgDir := filepath.Join(t.TempDir(), "AppData", "Roaming", "deepseek-agy")
	discoveredExe := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
	touchFile(t, discoveredExe)

	env := map[string]string{
		"LOCALAPPDATA":            localAppData,
		"DEEPSEEK_AGY_CONFIG_DIR": cfgDir,
		"DEEPSEEK_API_KEY":        "sk-win-env-key",
	}
	getenv := func(k string) string { return env[k] }

	fromEnv, err := LoadFromEnv(getenv)
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	if fromEnv.AppPath != discoveredExe {
		t.Fatalf("LoadFromEnv AppPath = %q, want %q", fromEnv.AppPath, discoveredExe)
	}
	if fromEnv.ConfigDir != cfgDir {
		t.Fatalf("LoadFromEnv ConfigDir = %q, want %q", fromEnv.ConfigDir, cfgDir)
	}
	if wantCerts := filepath.Join(cfgDir, "certs"); fromEnv.CertsDir() != wantCerts {
		t.Fatalf("LoadFromEnv CertsDir = %q, want %q", fromEnv.CertsDir(), wantCerts)
	}

	// LoadEffective starts from discovered Windows AppPath when nothing is stored.
	delete(env, "DEEPSEEK_API_KEY")
	effDefault, err := LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective(default): %v", err)
	}
	if effDefault.AppPath != discoveredExe {
		t.Fatalf("LoadEffective default AppPath = %q, want %q", effDefault.AppPath, discoveredExe)
	}

	// Stored config.json Windows path and credentials.json layer cleanly on Windows.
	storedExe := `C:\Tools\Antigravity 2\Antigravity.exe`
	if err := SaveStoredConfig(cfgDir, StoredConfig{AppPath: storedExe, Port: 24888}); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}
	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-win-stored-key")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}
	effStored, err := LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective(stored): %v", err)
	}
	if effStored.AppPath != storedExe {
		t.Fatalf("LoadEffective stored AppPath = %q, want %q", effStored.AppPath, storedExe)
	}
	if effStored.Port != 24888 || effStored.KeySource != KeySourceFile || effStored.DeepSeekAPIKey.Raw() != "sk-win-stored-key" {
		t.Fatalf("unexpected stored effective config: %+v", effStored)
	}

	// DEEPSEEK_AGY_APP_PATH overrides stored Windows path.
	overrideExe := `D:\Custom\Antigravity\Antigravity.exe`
	env["DEEPSEEK_AGY_APP_PATH"] = overrideExe
	effOverride, err := LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective(override): %v", err)
	}
	if effOverride.AppPath != overrideExe {
		t.Fatalf("LoadEffective override AppPath = %q, want %q", effOverride.AppPath, overrideExe)
	}
}

func TestWindowsAtomicStoreOverwriteReadOnlyAndConcurrent(t *testing.T) {
	t.Run("overwrite and delete read-only credentials file", func(t *testing.T) {
		cfgDir := filepath.Join(t.TempDir(), "deepseek-agy")
		if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-initial")); err != nil {
			t.Fatalf("initial SaveStoredAPIKey: %v", err)
		}
		credsPath := CredentialsFilePath(cfgDir)
		// Mark read-only (FILE_ATTRIBUTE_READONLY on Windows).
		if err := os.Chmod(credsPath, 0o400); err != nil {
			t.Fatalf("chmod 0400: %v", err)
		}

		if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-replaced")); err != nil {
			t.Fatalf("SaveStoredAPIKey over read-only file: %v", err)
		}
		creds, ok, err := LoadStoredCredentials(cfgDir)
		if err != nil || !ok || creds.DeepSeekAPIKey != "sk-replaced" {
			t.Fatalf("LoadStoredCredentials = (%+v, %v, %v), want sk-replaced", creds, ok, err)
		}

		// Mark read-only again and ensure DeleteStoredAPIKey removes it cleanly.
		if err := os.Chmod(credsPath, 0o400); err != nil {
			t.Fatalf("chmod 0400 before delete: %v", err)
		}
		removed, err := DeleteStoredAPIKey(cfgDir)
		if err != nil || !removed {
			t.Fatalf("DeleteStoredAPIKey over read-only file = (%v, %v), want (true, nil)", removed, err)
		}
		if _, statErr := os.Stat(credsPath); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("credentials.json still exists after delete: %v", statErr)
		}
	})

	t.Run("replacing existing directory fails without leaving temp files", func(t *testing.T) {
		cfgDir := t.TempDir()
		if err := os.MkdirAll(ConfigFilePath(cfgDir), 0o700); err != nil {
			t.Fatalf("mkdir config.json dir: %v", err)
		}
		if err := SaveStoredConfig(cfgDir, StoredConfig{Port: 24181}); err == nil {
			t.Fatal("expected SaveStoredConfig to fail when config.json is a directory")
		}
		matches, _ := filepath.Glob(tempFilePattern(cfgDir, "config.json"))
		if len(matches) != 0 {
			t.Fatalf("failed overwrite left temp files behind: %v", matches)
		}
	})

	t.Run("concurrent writers and readers succeed cleanly on Windows", func(t *testing.T) {
		cfgDir := t.TempDir()
		if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-seed")); err != nil {
			t.Fatalf("seed SaveStoredAPIKey: %v", err)
		}

		const writers = 12
		const readers = 6
		errCh := make(chan error, writers+readers)
		var wg sync.WaitGroup

		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				key := fmt.Sprintf("sk-parallel-win-%02d", id)
				if err := SaveStoredAPIKey(cfgDir, NewSecretString(key)); err != nil {
					errCh <- fmt.Errorf("writer %d: %w", id, err)
				}
			}(i)
		}
		for i := 0; i < readers; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for iter := 0; iter < 5; iter++ {
					creds, ok, err := LoadStoredCredentials(cfgDir)
					if err != nil {
						errCh <- fmt.Errorf("reader %d iter %d: %w", id, iter, err)
						return
					}
					if !ok || creds.DeepSeekAPIKey == "" {
						errCh <- fmt.Errorf("reader %d iter %d: missing or empty key (%+v, ok=%v)", id, iter, creds, ok)
						return
					}
				}
			}(i)
		}

		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}

		matches, _ := filepath.Glob(tempFilePattern(cfgDir, "credentials.json"))
		if len(matches) != 0 {
			t.Fatalf("concurrent saves left temp files behind: %v", matches)
		}
	})
}
