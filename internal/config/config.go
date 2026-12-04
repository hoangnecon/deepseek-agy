package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHost              = "127.0.0.1"
	DefaultPort              = 24181
	PlaceholderGeminiAPIKey  = "deepseek-agy-local"
	DefaultDeepSeekBaseURL   = "https://api.deepseek.com"
	DefaultGeminiBaseURL     = "https://generativelanguage.googleapis.com"
	DefaultAICodeBaseURL     = "https://aicode.googleapis.com"
	MaxDeepSeekBodyBytes     = int64(48 << 20)
	MaxCloudCodeBufferBytes  = int64(64 << 20)
	MaxAugmentedRespBytes    = int64(32 << 20)
	MaxSingleImageBytes      = 32 << 20
	ContextWindowTokens      = 1048576
	MaxOutputTokensLimit     = 393216
	MinClampedOutputTokens   = 1024
	CatalogHostReserveTokens = 40000
	SafetyHeadroomTokens     = 16384
	DefaultIdleWatchdog      = 12 * time.Minute

	// DefaultAppPath is the default macOS Antigravity 2.0 application bundle used by `launch`.
	// Cross-platform callers should use DefaultAppPathForEnv.
	DefaultAppPath = "/Applications/Antigravity 2.app"
)

// Key sources reported by Config.KeySource.
const (
	// KeySourceEnv means DEEPSEEK_API_KEY supplied the key for this process.
	KeySourceEnv = "env"
	// KeySourceFile means the key came from <config dir>/credentials.json.
	KeySourceFile = "file"
	// KeySourceNone means no key is configured.
	KeySourceNone = "none"
)

// DefaultCloudCodeURLs returns a fresh slice of CloudCode endpoints in primary-then-fallback order.
func DefaultCloudCodeURLs() []string {
	return []string{
		"https://daily-cloudcode-pa.googleapis.com",
		"https://cloudcode-pa.googleapis.com",
	}
}

// Config holds validated runtime configuration for the Deepseekagy gateway and CLI.
type Config struct {
	Host           string
	Port           int
	DeepSeekAPIKey SecretString
	// KeySource records where DeepSeekAPIKey came from: KeySourceEnv, KeySourceFile, or
	// KeySourceNone. It is informational only and never contains key material.
	KeySource       string
	DeepSeekBaseURL string
	GeminiBaseURL   string
	AICodeBaseURL   string
	CloudCodeURLs   []string
	ConfigDir       string
	// AppPath is the Antigravity 2.0 application bundle or executable the CLI launches.
	AppPath              string
	EnablePro            bool
	NoFast               bool
	AllowPassthroughOnly bool
	IdleWatchdog         time.Duration
}

// String implements fmt.Stringer with the API key redacted.
func (c Config) String() string {
	return fmt.Sprintf(
		"config{host=%s port=%d key_source=%s api_key=%s app_path=%s config_dir=%s enable_pro=%t no_fast=%t passthrough_only=%t idle_watchdog=%s}",
		c.Host, c.Port, c.keySourceLabel(), c.DeepSeekAPIKey.String(), c.AppPath, c.ConfigDir,
		c.EnablePro, c.NoFast, c.AllowPassthroughOnly, c.IdleWatchdog,
	)
}

// GoString implements fmt.GoStringer so %#v cannot expose the raw API key either.
func (c Config) GoString() string {
	return c.String()
}

func (c Config) keySourceLabel() string {
	if c.KeySource != "" {
		return c.KeySource
	}
	if c.DeepSeekAPIKey.IsEmpty() {
		return KeySourceNone
	}
	// A hand-built Config sets neither field; report that rather than guessing a source.
	return "unspecified"
}

// DefaultConfigDir resolves the user configuration directory for certs and local state.
func DefaultConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, "deepseek-agy"), nil
}

// LoadFromEnv loads default gateway settings overlaid with environment variables.
func LoadFromEnv(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfgDir := strings.TrimSpace(getenv("DEEPSEEK_AGY_CONFIG_DIR"))
	if cfgDir == "" {
		var err error
		cfgDir, err = DefaultConfigDir()
		if err != nil {
			return Config{}, err
		}
	}

	port := DefaultPort
	if rawPort := strings.TrimSpace(getenv("DEEPSEEK_AGY_PORT")); rawPort != "" {
		parsed, err := strconv.Atoi(rawPort)
		if err != nil {
			return Config{}, fmt.Errorf("invalid DEEPSEEK_AGY_PORT %q: %w", rawPort, err)
		}
		port = parsed
	}

	apiKey := NewSecretString(getenv("DEEPSEEK_API_KEY"))
	keySource := KeySourceNone
	if !apiKey.IsEmpty() {
		keySource = KeySourceEnv
	}

	return Config{
		Host:            DefaultHost,
		Port:            port,
		DeepSeekAPIKey:  apiKey,
		KeySource:       keySource,
		DeepSeekBaseURL: DefaultDeepSeekBaseURL,
		GeminiBaseURL:   DefaultGeminiBaseURL,
		AICodeBaseURL:   DefaultAICodeBaseURL,
		CloudCodeURLs:   DefaultCloudCodeURLs(),
		ConfigDir:       cfgDir,
		AppPath:         DefaultAppPathForEnv(getenv),
		EnablePro:       parseBoolEnv(getenv("DEEPSEEK_ENABLE_PRO")),
		NoFast:          parseBoolEnv(getenv("DEEPSEEK_DISABLE_FAST")),
		IdleWatchdog:    DefaultIdleWatchdog,
	}, nil
}

// LoadEffective resolves the effective CLI configuration by layering, lowest priority first:
// defaults, then <config dir>/config.json and <config dir>/credentials.json, then
// environment variables:
//
//	DEEPSEEK_API_KEY        overrides the stored API key
//	DEEPSEEK_AGY_HOST       overrides config.json host
//	DEEPSEEK_AGY_PORT       overrides config.json port (must be an integer)
//	DEEPSEEK_ENABLE_PRO     overrides config.json enable_pro
//	DEEPSEEK_DISABLE_FAST   overrides config.json no_fast
//	DEEPSEEK_AGY_APP_PATH   overrides config.json app_path
//	DEEPSEEK_AGY_CONFIG_DIR relocates the whole config directory
//
// An environment variable that is unset or empty is treated as absent, so a stored value
// survives. A non-empty DEEPSEEK_API_KEY wins over credentials.json and sets KeySource to
// KeySourceEnv; a key loaded from credentials.json sets KeySource to KeySourceFile. Missing
// files are not errors. The result is layered but not validated: callers decide whether
// Config.Validate applies (for example, `auth status` must work without a key).
func LoadEffective(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	cfgDir := strings.TrimSpace(getenv("DEEPSEEK_AGY_CONFIG_DIR"))
	if cfgDir == "" {
		var err error
		cfgDir, err = DefaultConfigDir()
		if err != nil {
			return Config{}, err
		}
	}

	cfg := Config{
		Host:            DefaultHost,
		Port:            DefaultPort,
		DeepSeekBaseURL: DefaultDeepSeekBaseURL,
		GeminiBaseURL:   DefaultGeminiBaseURL,
		AICodeBaseURL:   DefaultAICodeBaseURL,
		CloudCodeURLs:   DefaultCloudCodeURLs(),
		ConfigDir:       cfgDir,
		AppPath:         DefaultAppPathForEnv(getenv),
		KeySource:       KeySourceNone,
		IdleWatchdog:    DefaultIdleWatchdog,
	}

	stored, hasStored, err := LoadStoredConfig(cfgDir)
	if err != nil {
		return Config{}, err
	}
	if hasStored {
		if host := strings.TrimSpace(stored.Host); host != "" {
			cfg.Host = host
		}
		if stored.Port != 0 {
			cfg.Port = stored.Port
		}
		if stored.EnablePro != nil {
			cfg.EnablePro = *stored.EnablePro
		}
		if stored.NoFast != nil {
			cfg.NoFast = *stored.NoFast
		}
		if appPath := strings.TrimSpace(stored.AppPath); appPath != "" {
			cfg.AppPath = appPath
		}
	}

	creds, hasCreds, err := LoadStoredCredentials(cfgDir)
	if err != nil {
		return Config{}, err
	}
	if hasCreds {
		if key := NewSecretString(creds.DeepSeekAPIKey); !key.IsEmpty() {
			cfg.DeepSeekAPIKey = key
			cfg.KeySource = KeySourceFile
		}
	}

	if key := NewSecretString(getenv("DEEPSEEK_API_KEY")); !key.IsEmpty() {
		cfg.DeepSeekAPIKey = key
		cfg.KeySource = KeySourceEnv
	}
	if host := strings.TrimSpace(getenv("DEEPSEEK_AGY_HOST")); host != "" {
		cfg.Host = host
	}
	if rawPort := strings.TrimSpace(getenv("DEEPSEEK_AGY_PORT")); rawPort != "" {
		parsed, err := strconv.Atoi(rawPort)
		if err != nil {
			return Config{}, fmt.Errorf("invalid DEEPSEEK_AGY_PORT %q: %w", rawPort, err)
		}
		cfg.Port = parsed
	}
	if raw := strings.TrimSpace(getenv("DEEPSEEK_ENABLE_PRO")); raw != "" {
		cfg.EnablePro = parseBoolEnv(raw)
	}
	if raw := strings.TrimSpace(getenv("DEEPSEEK_DISABLE_FAST")); raw != "" {
		cfg.NoFast = parseBoolEnv(raw)
	}
	if appPath := strings.TrimSpace(getenv("DEEPSEEK_AGY_APP_PATH")); appPath != "" {
		cfg.AppPath = appPath
	}

	return cfg, nil
}

// IsLoopbackHost reports whether host names the local loopback interface without a port.
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.IsLoopback()
}

// Validate verifies loopback binding, port bounds, DeepSeek URL SSRF safety, and key presence.
func (c Config) Validate() error {
	if !IsLoopbackHost(c.Host) {
		return fmt.Errorf("host %q must be a loopback address (127.0.0.1, ::1, or localhost)", c.Host)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port %d must be between 1 and 65535", c.Port)
	}
	if !c.AllowPassthroughOnly && c.DeepSeekAPIKey.IsEmpty() {
		return errors.New("DEEPSEEK_API_KEY is required unless --allow-passthrough-only is set")
	}
	if c.IdleWatchdog <= 0 {
		return fmt.Errorf("idle watchdog duration %v must be positive", c.IdleWatchdog)
	}
	if err := validateDeepSeekBaseURL(c.DeepSeekBaseURL); err != nil {
		return err
	}
	return nil
}

// ListenAddr returns the host:port bind address formatted for IPv4, IPv6, or localhost.
func (c Config) ListenAddr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// CertsDir returns the local certificate storage directory under ConfigDir.
func (c Config) CertsDir() string {
	return filepath.Join(c.ConfigDir, "certs")
}

func validateDeepSeekBaseURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("DeepSeekBaseURL cannot be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid DeepSeekBaseURL %q: %w", raw, err)
	}
	if u.User != nil {
		return errors.New("DeepSeekBaseURL must not embed userinfo")
	}
	hostname := u.Hostname()
	if strings.EqualFold(u.Scheme, "https") && strings.EqualFold(hostname, "api.deepseek.com") {
		return nil
	}
	if (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) && IsLoopbackHost(hostname) {
		return nil
	}
	return fmt.Errorf("DeepSeekBaseURL %q must be https://api.deepseek.com or a loopback test endpoint", raw)
}

func parseBoolEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
