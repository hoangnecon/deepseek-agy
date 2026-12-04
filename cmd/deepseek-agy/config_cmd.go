package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/config"
)

// configKeys lists the settings `config set` and `config unset` accept, in help order.
var configKeys = []string{"host", "port", "enable-pro", "no-fast", "app-path"}

// configEnvVars maps each stored setting to the environment variable that overrides it, so
// `config set` can warn when a shell variable will win over the value just written.
var configEnvVars = map[string]string{
	"host":       "DEEPSEEK_AGY_HOST",
	"port":       "DEEPSEEK_AGY_PORT",
	"enable-pro": "DEEPSEEK_ENABLE_PRO",
	"no-fast":    "DEEPSEEK_DISABLE_FAST",
	"app-path":   "DEEPSEEK_AGY_APP_PATH",
}

// configShow is the effective, non-secret configuration printed by `config show`. It has no
// field for the API key, so a key can never be printed by construction.
type configShow struct {
	Host            string `json:"host"`
	Port            int    `json:"port"`
	EnablePro       bool   `json:"enablePro"`
	NoFast          bool   `json:"noFast"`
	AppPath         string `json:"appPath"`
	KeySource       string `json:"keySource"`
	ConfigDir       string `json:"configDir"`
	ConfigFile      string `json:"configFile"`
	CredentialsFile string `json:"credentialsFile"`
	CertsDir        string `json:"certsDir"`
}

func cmdConfig(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printConfigUsage(stderr)
		return 2
	}
	switch args[0] {
	case "show":
		return cmdConfigShow(args[1:], getenv, stdout, stderr)
	case "set":
		return cmdConfigSet(args[1:], getenv, stdout, stderr)
	case "unset":
		return cmdConfigUnset(args[1:], getenv, stdout, stderr)
	case "path":
		return cmdConfigPath(args[1:], getenv, stdout, stderr)
	case "help", "-h", "--help":
		printConfigUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown config subcommand %q\n\n", args[0])
		printConfigUsage(stderr)
		return 2
	}
}

func printConfigUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: deepseek-agy config <subcommand> [flags]

Subcommands:
  show     Print the effective configuration (never the API key)
  set      Store one setting: host, port, enable-pro, no-fast, app-path
  unset    Clear one stored setting so its default applies again
  path     Print the config dir, config.json, credentials.json, and certs/ paths

Flags:
  config show  --json

Precedence: CLI flag > environment variable > config.json > built-in default.
Environment: DEEPSEEK_AGY_HOST, DEEPSEEK_AGY_PORT, DEEPSEEK_ENABLE_PRO,
DEEPSEEK_DISABLE_FAST, DEEPSEEK_AGY_APP_PATH, DEEPSEEK_AGY_CONFIG_DIR.`)
}

func cmdConfigShow(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var jsonOut bool
	fs := flag.NewFlagSet("config show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&jsonOut, "json", false, "print the effective configuration as JSON")
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: deepseek-agy config show [--json]")
		return 2
	}

	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}

	show := configShow{
		Host:            cfg.Host,
		Port:            cfg.Port,
		EnablePro:       cfg.EnablePro,
		NoFast:          cfg.NoFast,
		AppPath:         cfg.AppPath,
		KeySource:       cfg.KeySource,
		ConfigDir:       cfg.ConfigDir,
		ConfigFile:      config.ConfigFilePath(cfg.ConfigDir),
		CredentialsFile: config.CredentialsFilePath(cfg.ConfigDir),
		CertsDir:        cfg.CertsDir(),
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(show)
		return 0
	}

	fmt.Fprintf(stdout, "host:             %s\n", show.Host)
	fmt.Fprintf(stdout, "port:             %d\n", show.Port)
	fmt.Fprintf(stdout, "enable-pro:       %t\n", show.EnablePro)
	fmt.Fprintf(stdout, "no-fast:          %t\n", show.NoFast)
	fmt.Fprintf(stdout, "app-path:         %s\n", show.AppPath)
	fmt.Fprintf(stdout, "key source:       %s\n", keySourceLabel(show.KeySource))
	fmt.Fprintf(stdout, "config dir:       %s\n", show.ConfigDir)
	fmt.Fprintf(stdout, "config file:      %s\n", show.ConfigFile)
	fmt.Fprintf(stdout, "credentials file: %s\n", show.CredentialsFile)
	fmt.Fprintf(stdout, "certs dir:        %s\n", show.CertsDir)
	return 0
}

func cmdConfigSet(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(stderr, "usage: deepseek-agy config set <"+strings.Join(configKeys, "|")+"> <value>")
		return 2
	}
	key, rawValue := fs.Arg(0), fs.Arg(1)
	if !isConfigKey(key) {
		fmt.Fprintf(stderr, "unknown config key %q; supported keys: %s\n", key, strings.Join(configKeys, ", "))
		return 2
	}

	dir, err := resolveConfigDir(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "config set: %v\n", err)
		return 1
	}
	stored, _, err := config.LoadStoredConfig(dir)
	if err != nil {
		fmt.Fprintf(stderr, "config set: %v\n", err)
		return 1
	}

	rendered, err := applyStoredValue(&stored, key, rawValue)
	if err != nil {
		fmt.Fprintf(stderr, "config set: %v\n", err)
		return 2
	}

	if err := config.SaveStoredConfig(dir, stored); err != nil {
		fmt.Fprintf(stderr, "config set: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "set %s = %s (saved to %s)\n", key, rendered, config.ConfigFilePath(dir))
	if envName := overrideEnvFor(key, getenv); envName != "" {
		fmt.Fprintf(stdout, "note: %s is set in this shell and overrides the stored value.\n", envName)
	}
	return 0
}

func cmdConfigUnset(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config unset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: deepseek-agy config unset <"+strings.Join(configKeys, "|")+">")
		return 2
	}
	key := fs.Arg(0)
	if !isConfigKey(key) {
		fmt.Fprintf(stderr, "unknown config key %q; supported keys: %s\n", key, strings.Join(configKeys, ", "))
		return 2
	}

	dir, err := resolveConfigDir(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "config unset: %v\n", err)
		return 1
	}
	stored, exists, err := config.LoadStoredConfig(dir)
	if err != nil {
		fmt.Fprintf(stderr, "config unset: %v\n", err)
		return 1
	}
	if !exists {
		fmt.Fprintf(stdout, "no stored config at %s; nothing to unset\n", config.ConfigFilePath(dir))
		return 0
	}

	clearStoredValue(&stored, key)
	if err := config.SaveStoredConfig(dir, stored); err != nil {
		fmt.Fprintf(stderr, "config unset: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "unset %s (built-in default applies); saved %s\n", key, config.ConfigFilePath(dir))
	if envName := overrideEnvFor(key, getenv); envName != "" {
		fmt.Fprintf(stdout, "note: %s is set in this shell and still overrides the default.\n", envName)
	}
	return 0
}

func cmdConfigPath(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config path", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: deepseek-agy config path")
		return 2
	}
	dir, err := resolveConfigDir(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "config path: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "config dir:       %s\n", dir)
	fmt.Fprintf(stdout, "config file:      %s\n", config.ConfigFilePath(dir))
	fmt.Fprintf(stdout, "credentials file: %s\n", config.CredentialsFilePath(dir))
	fmt.Fprintf(stdout, "certs dir:        %s\n", config.Config{ConfigDir: dir}.CertsDir())
	return 0
}

func isConfigKey(key string) bool {
	for _, known := range configKeys {
		if key == known {
			return true
		}
	}
	return false
}

// applyStoredValue validates rawValue for key, writes it into stored, and returns the value
// as it will be persisted for display. Invalid input is rejected before any file is written.
func applyStoredValue(stored *config.StoredConfig, key, rawValue string) (string, error) {
	switch key {
	case "host":
		host := strings.TrimSpace(rawValue)
		if !config.IsLoopbackHost(host) {
			return "", fmt.Errorf("host %q must be a loopback address (127.0.0.1, ::1, or localhost)", rawValue)
		}
		stored.Host = host
		return host, nil
	case "port":
		port, err := strconv.Atoi(strings.TrimSpace(rawValue))
		if err != nil || port < 1 || port > 65535 {
			return "", fmt.Errorf("port %q must be an integer between 1 and 65535", rawValue)
		}
		stored.Port = port
		return strconv.Itoa(port), nil
	case "enable-pro", "no-fast":
		value, err := parseBoolValue(rawValue)
		if err != nil {
			return "", fmt.Errorf("%s: %w", key, err)
		}
		if key == "enable-pro" {
			stored.EnablePro = &value
		} else {
			stored.NoFast = &value
		}
		return strconv.FormatBool(value), nil
	case "app-path":
		appPath := strings.TrimSpace(rawValue)
		if appPath == "" {
			return "", fmt.Errorf("app-path must not be empty")
		}
		stored.AppPath = appPath
		return appPath, nil
	default:
		return "", fmt.Errorf("unknown config key %q", key)
	}
}

// clearStoredValue resets one field to its zero value, which the loader treats as "use the
// built-in default". Other stored settings are preserved.
func clearStoredValue(stored *config.StoredConfig, key string) {
	switch key {
	case "host":
		stored.Host = ""
	case "port":
		stored.Port = 0
	case "enable-pro":
		stored.EnablePro = nil
	case "no-fast":
		stored.NoFast = nil
	case "app-path":
		stored.AppPath = ""
	}
}

// parseBoolValue accepts the same spellings as the config package's environment parsing.
func parseBoolValue(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q (use true or false)", raw)
	}
}

// overrideEnvFor names the environment variable that currently overrides key, if any.
func overrideEnvFor(key string, getenv func(string) string) string {
	name := configEnvVars[key]
	if name == "" {
		return ""
	}
	if strings.TrimSpace(getenv(name)) != "" {
		return name
	}
	return ""
}
