package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSecretStringMasksAndRedacts(t *testing.T) {
	sec := NewSecretString("  sk-deepseek-secret-999  ")
	if sec.IsEmpty() {
		t.Fatal("expected non-empty SecretString")
	}
	if got := sec.Raw(); got != "sk-deepseek-secret-999" {
		t.Fatalf("Raw() = %q, want trimmed secret", got)
	}

	formatted := fmt.Sprintf("%s|%v|%#v", sec, sec, sec)
	if strings.Contains(formatted, "sk-deepseek-secret-999") {
		t.Fatalf("fmt leaked raw secret: %q", formatted)
	}
	if formatted != "[REDACTED]|[REDACTED]|[REDACTED]" {
		t.Fatalf("unexpected formatted output: %q", formatted)
	}

	payload, err := json.Marshal(struct {
		Key SecretString `json:"key"`
	}{Key: sec})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if string(payload) != `{"key":"[REDACTED]"}` {
		t.Fatalf("json.Marshal = %s, want redacted", payload)
	}

	empty := NewSecretString("   \t ")
	if !empty.IsEmpty() || empty.String() != "" || empty.GoString() != "" {
		t.Fatalf("expected whitespace secret to normalize to empty, got %#v", empty)
	}
	emptyJSON, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("json.Marshal empty: %v", err)
	}
	if string(emptyJSON) != `""` {
		t.Fatalf("empty SecretString JSON = %s, want %q", emptyJSON, "")
	}

	sec2 := NewSecretString("sk-other-456")
	shortSec := NewSecretString("sk-other")
	redacted := RedactSecrets("POST failed key=sk-deepseek-secret-999 alt=sk-other-456", sec, empty, shortSec, sec2)
	want := "POST failed key=[REDACTED] alt=[REDACTED]"
	if redacted != want {
		t.Fatalf("RedactSecrets = %q, want %q", redacted, want)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestConfigDefaultsAndEnvParsing(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	cfg, err := LoadFromEnv(emptyEnv)
	if err != nil {
		t.Fatalf("LoadFromEnv(empty): %v", err)
	}
	if cfg.Host != "127.0.0.1" {
		t.Fatalf("Host = %q, want 127.0.0.1", cfg.Host)
	}
	if cfg.Port != 24181 {
		t.Fatalf("Port = %d, want 24181", cfg.Port)
	}
	if cfg.ListenAddr() != "127.0.0.1:24181" {
		t.Fatalf("ListenAddr() = %q, want 127.0.0.1:24181", cfg.ListenAddr())
	}
	if cfg.DeepSeekBaseURL != "https://api.deepseek.com" {
		t.Fatalf("DeepSeekBaseURL = %q", cfg.DeepSeekBaseURL)
	}
	if cfg.GeminiBaseURL != "https://generativelanguage.googleapis.com" {
		t.Fatalf("GeminiBaseURL = %q", cfg.GeminiBaseURL)
	}
	if cfg.AICodeBaseURL != "https://aicode.googleapis.com" {
		t.Fatalf("AICodeBaseURL = %q", cfg.AICodeBaseURL)
	}
	if cfg.IdleWatchdog != 12*time.Minute {
		t.Fatalf("IdleWatchdog = %v, want 12m", cfg.IdleWatchdog)
	}
	if cfg.EnablePro || cfg.NoFast || cfg.AllowPassthroughOnly {
		t.Fatalf("expected optional booleans false by default: %+v", cfg)
	}
	wantAppPath := DefaultAppPathForEnv(emptyEnv)
	if cfg.AppPath != wantAppPath {
		t.Fatalf("AppPath = %q, want %q", cfg.AppPath, wantAppPath)
	}
	if runtime.GOOS != "windows" && wantAppPath != DefaultAppPath {
		t.Fatalf("DefaultAppPathForEnv on %s = %q, want %q", runtime.GOOS, wantAppPath, DefaultAppPath)
	}
	if cfg.KeySource != KeySourceNone {
		t.Fatalf("KeySource = %q, want %q for an empty environment", cfg.KeySource, KeySourceNone)
	}
	if len(cfg.CloudCodeURLs) != 2 ||
		cfg.CloudCodeURLs[0] != "https://daily-cloudcode-pa.googleapis.com" ||
		cfg.CloudCodeURLs[1] != "https://cloudcode-pa.googleapis.com" {
		t.Fatalf("unexpected CloudCodeURLs = %v", cfg.CloudCodeURLs)
	}
	// Mutating DefaultCloudCodeURLs() output must not mutate future defaults.
	s := DefaultCloudCodeURLs()
	s[0] = "https://mutated.invalid"
	if DefaultCloudCodeURLs()[0] != "https://daily-cloudcode-pa.googleapis.com" {
		t.Fatal("DefaultCloudCodeURLs returned shared slice")
	}

	wantSuffix := filepath.Join("deepseek-agy", "certs")
	if !strings.HasSuffix(cfg.CertsDir(), wantSuffix) {
		t.Fatalf("CertsDir() = %q, expected suffix %q", cfg.CertsDir(), wantSuffix)
	}

	env := map[string]string{
		"DEEPSEEK_API_KEY":        "sk-live-test",
		"DEEPSEEK_ENABLE_PRO":     "true",
		"DEEPSEEK_DISABLE_FAST":   "1",
		"DEEPSEEK_AGY_PORT":       "24199",
		"DEEPSEEK_AGY_CONFIG_DIR": "/tmp/ds-agy-test",
	}
	cfg2, err := LoadFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadFromEnv(populated): %v", err)
	}
	if cfg2.DeepSeekAPIKey.Raw() != "sk-live-test" || !cfg2.EnablePro || !cfg2.NoFast || cfg2.Port != 24199 {
		t.Fatalf("unexpected env parsed config: %+v", cfg2)
	}
	if cfg2.KeySource != KeySourceEnv {
		t.Fatalf("KeySource = %q, want %q when DEEPSEEK_API_KEY is set", cfg2.KeySource, KeySourceEnv)
	}
	if cfg2.CertsDir() != filepath.Join("/tmp/ds-agy-test", "certs") {
		t.Fatalf("CertsDir() = %q", cfg2.CertsDir())
	}

	if _, err := LoadFromEnv(func(k string) string {
		if k == "DEEPSEEK_AGY_PORT" {
			return "abc"
		}
		return ""
	}); err == nil {
		t.Fatal("expected error for non-numeric DEEPSEEK_AGY_PORT")
	}
}

func TestConfigValidateLoopbackAndKeyRules(t *testing.T) {
	baseValid := func() Config {
		return Config{
			Host:            DefaultHost,
			Port:            DefaultPort,
			DeepSeekAPIKey:  NewSecretString("sk-test-123"),
			DeepSeekBaseURL: DefaultDeepSeekBaseURL,
			GeminiBaseURL:   DefaultGeminiBaseURL,
			AICodeBaseURL:   DefaultAICodeBaseURL,
			CloudCodeURLs:   DefaultCloudCodeURLs(),
			ConfigDir:       "/tmp/ds-agy",
			IdleWatchdog:    DefaultIdleWatchdog,
		}
	}

	for _, host := range []string{"127.0.0.1", "::1", "localhost", "LOCALHOST"} {
		c := baseValid()
		c.Host = host
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(%q) unexpected error: %v", host, err)
		}
	}

	c6 := baseValid()
	c6.Host = "::1"
	if got := c6.ListenAddr(); got != "[::1]:24181" {
		t.Fatalf("IPv6 ListenAddr() = %q, want [::1]:24181", got)
	}

	for _, badHost := range []string{"", "0.0.0.0", "::", "192.168.1.10", "example.com", "127.0.0.1:8080"} {
		c := baseValid()
		c.Host = badHost
		if err := c.Validate(); err == nil {
			t.Errorf("expected Validate error for non-loopback host %q", badHost)
		}
	}

	for _, badPort := range []int{0, -1, 65536} {
		c := baseValid()
		c.Port = badPort
		if err := c.Validate(); err == nil {
			t.Errorf("expected Validate error for invalid port %d", badPort)
		}
	}

	noKey := baseValid()
	noKey.DeepSeekAPIKey = SecretString{}
	if err := noKey.Validate(); err == nil {
		t.Fatal("expected Validate error when DEEPSEEK_API_KEY is missing")
	}
	noKey.AllowPassthroughOnly = true
	if err := noKey.Validate(); err != nil {
		t.Fatalf("expected AllowPassthroughOnly to permit empty DeepSeekAPIKey: %v", err)
	}

	for _, okURL := range []string{
		"https://api.deepseek.com",
		"http://127.0.0.1:18080",
		"http://localhost:9000",
		"https://[::1]:9443",
	} {
		c := baseValid()
		c.DeepSeekBaseURL = okURL
		if err := c.Validate(); err != nil {
			t.Errorf("expected DeepSeekBaseURL %q to be valid, got: %v", okURL, err)
		}
	}

	for _, badURL := range []string{
		"",
		"http://api.deepseek.com",
		"https://user:pass@api.deepseek.com",
		"https://evil.example.com",
		"ftp://127.0.0.1:21",
		"://bad-url",
	} {
		c := baseValid()
		c.DeepSeekBaseURL = badURL
		if err := c.Validate(); err == nil {
			t.Errorf("expected Validate error for DeepSeekBaseURL %q", badURL)
		}
	}

	zeroWatchdog := baseValid()
	zeroWatchdog.IdleWatchdog = 0
	if err := zeroWatchdog.Validate(); err == nil {
		t.Fatal("expected Validate error for non-positive IdleWatchdog")
	}
}

func TestLoadEffectiveDefaultsWhenNothingIsConfigured(t *testing.T) {
	cfgDir := t.TempDir()
	getenv := func(k string) string {
		if k == "DEEPSEEK_AGY_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	}

	cfg, err := LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if cfg.Host != DefaultHost || cfg.Port != DefaultPort {
		t.Fatalf("Host/Port = %q/%d, want defaults %q/%d", cfg.Host, cfg.Port, DefaultHost, DefaultPort)
	}
	if cfg.ConfigDir != cfgDir {
		t.Fatalf("ConfigDir = %q, want %q", cfg.ConfigDir, cfgDir)
	}
	wantAppPath := DefaultAppPathForEnv(getenv)
	if cfg.AppPath != wantAppPath {
		t.Fatalf("AppPath = %q, want default %q", cfg.AppPath, wantAppPath)
	}
	if !cfg.DeepSeekAPIKey.IsEmpty() || cfg.KeySource != KeySourceNone {
		t.Fatalf("key = %q/%q, want empty and %q", cfg.DeepSeekAPIKey.Raw(), cfg.KeySource, KeySourceNone)
	}
	if cfg.EnablePro || cfg.NoFast {
		t.Fatalf("EnablePro/NoFast = %v/%v, want false/false", cfg.EnablePro, cfg.NoFast)
	}
	if cfg.DeepSeekBaseURL != DefaultDeepSeekBaseURL || cfg.IdleWatchdog != DefaultIdleWatchdog {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected Validate to fail without any API key")
	}
}

func TestLoadEffectiveLayersStoredFilesUnderDefaults(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "deepseek-agy")
	stored := StoredConfig{
		Host:      "::1",
		Port:      25123,
		EnablePro: boolPtr(true),
		NoFast:    boolPtr(true),
		AppPath:   "/Applications/Antigravity Custom.app",
	}
	if err := SaveStoredConfig(cfgDir, stored); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}
	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-from-credentials-file")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}

	cfg, err := LoadEffective(func(k string) string {
		if k == "DEEPSEEK_AGY_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if cfg.Host != "::1" || cfg.Port != 25123 {
		t.Fatalf("Host/Port = %q/%d, want file values ::1/25123", cfg.Host, cfg.Port)
	}
	if !cfg.EnablePro || !cfg.NoFast {
		t.Fatalf("EnablePro/NoFast = %v/%v, want true/true from config.json", cfg.EnablePro, cfg.NoFast)
	}
	if cfg.AppPath != "/Applications/Antigravity Custom.app" {
		t.Fatalf("AppPath = %q, want the stored path", cfg.AppPath)
	}
	if cfg.DeepSeekAPIKey.Raw() != "sk-from-credentials-file" {
		t.Fatalf("DeepSeekAPIKey = %q, want the stored key", cfg.DeepSeekAPIKey.Raw())
	}
	if cfg.KeySource != KeySourceFile {
		t.Fatalf("KeySource = %q, want %q", cfg.KeySource, KeySourceFile)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.ListenAddr() != "[::1]:25123" {
		t.Fatalf("ListenAddr() = %q, want [::1]:25123", cfg.ListenAddr())
	}
}

func TestLoadEffectiveEnvOverridesStoredFiles(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "deepseek-agy")
	if err := SaveStoredConfig(cfgDir, StoredConfig{
		Host:      "::1",
		Port:      25123,
		EnablePro: boolPtr(true),
		NoFast:    boolPtr(true),
		AppPath:   "/Applications/Antigravity Stored.app",
	}); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}
	if err := SaveStoredAPIKey(cfgDir, NewSecretString("sk-file-key")); err != nil {
		t.Fatalf("SaveStoredAPIKey: %v", err)
	}

	env := map[string]string{
		"DEEPSEEK_AGY_CONFIG_DIR": cfgDir,
		"DEEPSEEK_API_KEY":        "sk-env-key",
		"DEEPSEEK_AGY_HOST":       "localhost",
		"DEEPSEEK_AGY_PORT":       "26001",
		"DEEPSEEK_ENABLE_PRO":     "", // empty means unset: stored true must survive
		"DEEPSEEK_DISABLE_FAST":   "false",
		"DEEPSEEK_AGY_APP_PATH":   "/Applications/Antigravity Env.app",
	}
	cfg, err := LoadEffective(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if cfg.Host != "localhost" || cfg.Port != 26001 {
		t.Fatalf("Host/Port = %q/%d, want env values localhost/26001", cfg.Host, cfg.Port)
	}
	if !cfg.EnablePro {
		t.Fatal("EnablePro = false: an empty env var must not clobber the stored true")
	}
	if cfg.NoFast {
		t.Fatal("NoFast = true: DEEPSEEK_DISABLE_FAST=false must override the stored true")
	}
	if cfg.AppPath != "/Applications/Antigravity Env.app" {
		t.Fatalf("AppPath = %q, want the env value", cfg.AppPath)
	}
	if cfg.DeepSeekAPIKey.Raw() != "sk-env-key" {
		t.Fatalf("DeepSeekAPIKey = %q, want the env key to win over credentials.json", cfg.DeepSeekAPIKey.Raw())
	}
	if cfg.KeySource != KeySourceEnv {
		t.Fatalf("KeySource = %q, want %q", cfg.KeySource, KeySourceEnv)
	}
}

func TestLoadEffectivePartialStoredConfigKeepsDefaults(t *testing.T) {
	cfgDir := t.TempDir()
	// Only port is stored: host and AppPath must stay at their defaults.
	if err := SaveStoredConfig(cfgDir, StoredConfig{Port: 24999}); err != nil {
		t.Fatalf("SaveStoredConfig: %v", err)
	}
	getenv := func(k string) string {
		if k == "DEEPSEEK_AGY_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	}
	cfg, err := LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	wantAppPath := DefaultAppPathForEnv(getenv)
	if cfg.Host != DefaultHost || cfg.AppPath != wantAppPath {
		t.Fatalf("Host/AppPath = %q/%q, want defaults %q/%q", cfg.Host, cfg.AppPath, DefaultHost, wantAppPath)
	}
	if cfg.Port != 24999 {
		t.Fatalf("Port = %d, want 24999", cfg.Port)
	}
}

func TestLoadEffectiveRejectsInvalidPortAndMalformedFiles(t *testing.T) {
	cfgDir := t.TempDir()
	if _, err := LoadEffective(func(k string) string {
		switch k {
		case "DEEPSEEK_AGY_CONFIG_DIR":
			return cfgDir
		case "DEEPSEEK_AGY_PORT":
			return "not-a-port"
		}
		return ""
	}); err == nil {
		t.Fatal("expected error for a non-numeric DEEPSEEK_AGY_PORT")
	} else if !strings.Contains(err.Error(), "DEEPSEEK_AGY_PORT") {
		t.Fatalf("error should name DEEPSEEK_AGY_PORT, got: %v", err)
	}

	badDir := t.TempDir()
	writeFileWithMode(t, ConfigFilePath(badDir), []byte("{not json"), 0o644)
	if _, err := LoadEffective(func(k string) string {
		if k == "DEEPSEEK_AGY_CONFIG_DIR" {
			return badDir
		}
		return ""
	}); err == nil {
		t.Fatal("expected LoadEffective to propagate a malformed config.json error")
	}
}

func TestLoadEffectivePropagatesInsecureCredentialsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	const secret = "sk-insecure-effective-key"
	cfgDir := t.TempDir()
	writeFileWithMode(t, CredentialsFilePath(cfgDir), []byte(`{"deepseek_api_key":"`+secret+`"}`), 0o644)

	_, err := LoadEffective(func(k string) string {
		if k == "DEEPSEEK_AGY_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	})
	if err == nil {
		t.Fatal("expected LoadEffective to refuse a group/world-readable credentials.json")
	}
	if !errors.Is(err, ErrInsecureCredentialsPerms) {
		t.Fatalf("error = %v, want ErrInsecureCredentialsPerms", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the API key: %v", err)
	}
}

func TestConfigFormattingRedactsAPIKey(t *testing.T) {
	const secret = "sk-format-canary-13579"
	cfg := Config{
		Host:           DefaultHost,
		Port:           DefaultPort,
		DeepSeekAPIKey: NewSecretString(secret),
		KeySource:      KeySourceEnv,
		AppPath:        DefaultAppPath,
		ConfigDir:      "/tmp/ds-agy-format",
	}
	formatted := fmt.Sprintf("%v\n%+v\n%s\n%#v", cfg, cfg, cfg, cfg)
	if strings.Contains(formatted, secret) {
		t.Fatalf("Config formatting leaked the raw API key: %s", formatted)
	}
	if !strings.Contains(formatted, "[REDACTED]") {
		t.Fatalf("Config formatting should mark the redacted key: %s", formatted)
	}
}

func TestLoadEffectiveNilGetenvUsesProcessEnvironment(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("DEEPSEEK_AGY_CONFIG_DIR", cfgDir)

	cfg, err := LoadEffective(nil)
	if err != nil {
		t.Fatalf("LoadEffective(nil): %v", err)
	}
	if cfg.ConfigDir != cfgDir {
		t.Fatalf("ConfigDir = %q, want %q from the process environment", cfg.ConfigDir, cfgDir)
	}
	switch cfg.KeySource {
	case KeySourceEnv, KeySourceFile, KeySourceNone:
	default:
		t.Fatalf("KeySource = %q, want one of env/file/none", cfg.KeySource)
	}
}
