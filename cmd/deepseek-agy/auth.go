package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
)

// authAPI is the subset of the DeepSeek client the auth and config commands use, so tests
// can substitute a stub without a network round trip.
type authAPI interface {
	ListModels(ctx context.Context) (*deepseek.ModelsResponse, error)
	GetBalance(ctx context.Context) (*deepseek.BalanceResponse, error)
}

// authDeps carries every external dependency of the auth commands: environment, streams,
// the interactive secret reader, and the DeepSeek client factory.
type authDeps struct {
	Getenv     func(string) string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	ReadSecret func(prompt string) (string, error)
	NewAPI     func(baseURL string, key config.SecretString) authAPI
}

// withDefaults fills unset dependencies with production behavior.
func (d authDeps) withDefaults() authDeps {
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.Stdin == nil {
		d.Stdin = strings.NewReader("")
	}
	if d.Stdout == nil {
		d.Stdout = io.Discard
	}
	if d.Stderr == nil {
		d.Stderr = io.Discard
	}
	if d.NewAPI == nil {
		d.NewAPI = func(baseURL string, key config.SecretString) authAPI {
			return deepseek.NewClient(baseURL, key, 30*time.Second)
		}
	}
	if d.ReadSecret == nil {
		d.ReadSecret = func(prompt string) (string, error) {
			return promptSecret(d.Stdin, d.Stdout, prompt)
		}
	}
	return d
}

// resolveConfigDir mirrors the config package's directory resolution without reading any
// file. Repair commands (auth login, auth logout) must work even when credentials.json is
// currently unreadable because its permissions are too open.
func resolveConfigDir(getenv func(string) string) (string, error) {
	if dir := strings.TrimSpace(getenv("DEEPSEEK_AGY_CONFIG_DIR")); dir != "" {
		return dir, nil
	}
	return config.DefaultConfigDir()
}

// maskAPIKey renders a key for display: four leading and four trailing characters around
// an ellipsis, or only asterisks for keys too short to mask usefully. It never returns the
// full key, so it is safe to print and to include in logs.
func maskAPIKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) < 12 {
		return strings.Repeat("*", len(trimmed))
	}
	return trimmed[:4] + "..." + trimmed[len(trimmed)-4:]
}

// keySourceLabel renders a Config.KeySource value for humans.
func keySourceLabel(source string) string {
	switch source {
	case config.KeySourceEnv:
		return "env (DEEPSEEK_API_KEY)"
	case config.KeySourceFile:
		return "file (credentials.json)"
	case config.KeySourceNone:
		return "none"
	default:
		return source
	}
}

// errEmptyKey is returned when a prompt or --stdin supplied no key material.
var errEmptyKey = errors.New("no API key provided")

// readKeyLine reads exactly one trimmed line and rejects empty input, so a stray newline is
// never stored as a credential.
func readKeyLine(r io.Reader) (string, error) {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read api key from stdin: %w", err)
	}
	key := strings.TrimSpace(line)
	if key == "" {
		return "", errEmptyKey
	}
	return key, nil
}

// isTerminal reports whether f is attached to a character device, and therefore to a user
// who can answer a hidden prompt.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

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

// echoRestorer restores terminal echo at most once, whether the normal return path or the
// signal path gets there first.
type echoRestorer struct {
	once    sync.Once
	restore func()
}

// Restore runs the restore function exactly once.
func (e *echoRestorer) Restore() {
	if e == nil || e.restore == nil {
		return
	}
	e.once.Do(e.restore)
}

// promptSecret writes prompt and reads one secret line. When stdin is a terminal, echo is
// disabled for the read and always restored: on normal return, on a read error, and after
// Ctrl+C/SIGTERM, where echo is restored before the signal is re-raised so the shell still
// sees a normal interrupt exit. Otherwise a plain line is read.
func promptSecret(stdin io.Reader, stdout io.Writer, prompt string) (string, error) {
	fmt.Fprint(stdout, prompt)
	f, ok := stdin.(*os.File)
	if !ok || !isTerminal(f) {
		return readKeyLine(stdin)
	}
	restore, err := disableEcho(f)
	if err != nil {
		// Echo could not be disabled; a visible read is better than refusing to log in.
		return readKeyLine(f)
	}
	echo := &echoRestorer{restore: restore}
	defer echo.Restore()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-sigCh:
			echo.Restore()
			fmt.Fprintln(stdout)
			signal.Stop(sigCh)
			reRaiseSignal(sig)
		case <-done:
		}
	}()

	key, readErr := readKeyLine(f)
	close(done)
	signal.Stop(sigCh)
	fmt.Fprintln(stdout)
	return key, readErr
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

// modelIDs extracts model identifiers from a GET /models response.
func modelIDs(resp *deepseek.ModelsResponse) []string {
	if resp == nil {
		return nil
	}
	ids := make([]string, 0, len(resp.Data))
	for _, m := range resp.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// printBalanceInfo renders a balance snapshot as one line per currency.
func printBalanceInfo(w io.Writer, available bool, infos []deepseek.BalanceInfo) {
	if !available {
		fmt.Fprintln(w, "balance:          account reports no available balance")
		return
	}
	if len(infos) == 0 {
		fmt.Fprintln(w, "balance:          no balance entries returned")
		return
	}
	for _, b := range infos {
		fmt.Fprintf(w, "balance:          %s %s (granted %s, topped up %s)\n",
			b.Currency, b.TotalBalance, b.GrantedBalance, b.ToppedUpBalance)
	}
}

func cmdAuth(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	return cmdAuthWithDeps(args, authDeps{Getenv: getenv, Stdin: stdin, Stdout: stdout, Stderr: stderr})
}

// cmdAuthWithDeps dispatches `auth` with injectable dependencies so tests never touch the
// network, the real terminal, or the user's real config directory.
func cmdAuthWithDeps(args []string, deps authDeps) int {
	deps = deps.withDefaults()
	if len(args) == 0 {
		printAuthUsage(deps.Stderr)
		return 2
	}
	switch args[0] {
	case "login":
		return cmdAuthLogin(args[1:], deps)
	case "status":
		return cmdAuthStatus(args[1:], deps)
	case "logout":
		return cmdAuthLogout(args[1:], deps)
	case "help", "-h", "--help":
		printAuthUsage(deps.Stdout)
		return 0
	default:
		fmt.Fprintf(deps.Stderr, "unknown auth subcommand %q\n\n", args[0])
		printAuthUsage(deps.Stderr)
		return 2
	}
}

func printAuthUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: deepseek-agy auth <subcommand> [flags]

Subcommands:
  login     Verify a DeepSeek API key and store it in credentials.json (0600)
  status    Show the key source, masked key, live models, and balance
  logout    Remove the stored API key

Flags:
  auth login   --key <key> | --stdin | (interactive prompt), --no-verify
  auth status  --json, --offline

Precedence: CLI flag > DEEPSEEK_API_KEY > credentials.json > defaults.`)
}

func cmdAuthLogin(args []string, deps authDeps) int {
	deps = deps.withDefaults()

	var (
		keyFlag   string
		fromStdin bool
		noVerify  bool
	)
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	fs.StringVar(&keyFlag, "key", "", "API key to store (visible in shell history; prefer --stdin or the prompt)")
	fs.BoolVar(&fromStdin, "stdin", false, "read the API key from one line on stdin")
	fs.BoolVar(&noVerify, "no-verify", false, "store the key without verifying it against DeepSeek")
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(deps.Stderr, "usage: deepseek-agy auth login [--key <key> | --stdin] [--no-verify]")
		return 2
	}

	keySet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "key" {
			keySet = true
		}
	})
	if keySet && fromStdin {
		fmt.Fprintln(deps.Stderr, "auth login: pass only one of --key or --stdin")
		return 2
	}

	var key string
	switch {
	case keySet:
		key = strings.TrimSpace(keyFlag)
		if key == "" {
			fmt.Fprintln(deps.Stderr, "auth login: --key must not be empty")
			return 2
		}
	case fromStdin:
		line, err := readKeyLine(deps.Stdin)
		if err != nil {
			fmt.Fprintf(deps.Stderr, "auth login: %v\n", err)
			return 1
		}
		key = line
	default:
		line, err := deps.ReadSecret("DeepSeek API key: ")
		if err != nil {
			fmt.Fprintf(deps.Stderr, "auth login: %v\n", err)
			return 1
		}
		key = strings.TrimSpace(line)
		if key == "" {
			fmt.Fprintln(deps.Stderr, "auth login: no API key provided")
			return 1
		}
	}

	secret := config.NewSecretString(key)
	if secret.IsEmpty() {
		fmt.Fprintln(deps.Stderr, "auth login: no API key provided")
		return 1
	}

	// Resolve the config directory directly rather than through LoadEffective: login is the
	// repair path for a credentials.json whose permissions are currently too open.
	cfgDir, err := resolveConfigDir(deps.Getenv)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "auth login: %v\n", err)
		return 1
	}

	var models *deepseek.ModelsResponse
	var balance *deepseek.BalanceResponse
	if !noVerify {
		client := deps.NewAPI(config.DefaultDeepSeekBaseURL, secret)
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		verified, verifyErr := client.ListModels(ctx)
		if verifyErr != nil {
			fmt.Fprintf(deps.Stderr, "auth login: key verification failed: %s\n",
				config.RedactSecrets(verifyErr.Error(), secret))
			fmt.Fprintln(deps.Stderr, `hint: check the key at https://platform.deepseek.com/api_keys, or pass --no-verify to store it anyway`)
			return 1
		}
		models = verified

		// Balance is informational: a key that lists models is usable even if the balance
		// endpoint is unavailable.
		if got, balanceErr := client.GetBalance(ctx); balanceErr != nil {
			fmt.Fprintf(deps.Stdout, "note: balance unavailable (%s)\n",
				config.RedactSecrets(balanceErr.Error(), secret))
		} else {
			balance = got
		}
	}

	if err := config.SaveStoredAPIKey(cfgDir, secret); err != nil {
		fmt.Fprintf(deps.Stderr, "auth login: save credentials: %v\n", err)
		return 1
	}

	fmt.Fprintf(deps.Stdout, "Stored DeepSeek API key %s in %s (mode 0600).\n",
		maskAPIKey(key), config.CredentialsFilePath(cfgDir))
	if models != nil {
		fmt.Fprintf(deps.Stdout, "Verified GET /models: %d models (%s).\n",
			len(models.Data), strings.Join(modelIDs(models), ", "))
	} else {
		fmt.Fprintln(deps.Stdout, "Stored without verification (--no-verify).")
	}
	if balance != nil {
		printBalanceInfo(deps.Stdout, balance.IsAvailable, balance.BalanceInfos)
	}
	if strings.TrimSpace(deps.Getenv("DEEPSEEK_API_KEY")) != "" {
		fmt.Fprintln(deps.Stdout, "note: DEEPSEEK_API_KEY is set in this shell and takes precedence over credentials.json; unset it to use the stored key.")
	}
	return 0
}

// authStatusReport is the machine-readable shape of `auth status --json`. It never carries
// key material, only the masked form.
type authStatusReport struct {
	OK                 bool                   `json:"ok"`
	KeySource          string                 `json:"keySource"`
	APIKeyMasked       string                 `json:"apiKeyMasked,omitempty"`
	CredentialsFile    string                 `json:"credentialsFile"`
	CredentialsPresent bool                   `json:"credentialsFilePresent"`
	CredentialsUpdated string                 `json:"credentialsUpdatedAt,omitempty"`
	ConfigFile         string                 `json:"configFile"`
	ConfigDir          string                 `json:"configDir"`
	EnvOverridesStored bool                   `json:"envOverridesStoredKey"`
	Online             bool                   `json:"online"`
	Models             []string               `json:"models,omitempty"`
	BalanceAvailable   *bool                  `json:"balanceAvailable,omitempty"`
	Balances           []deepseek.BalanceInfo `json:"balances,omitempty"`
	Warnings           []string               `json:"warnings,omitempty"`
	Error              string                 `json:"error,omitempty"`
	Hint               string                 `json:"hint,omitempty"`
}

func cmdAuthStatus(args []string, deps authDeps) int {
	deps = deps.withDefaults()

	var jsonOut, offline bool
	fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	fs.BoolVar(&jsonOut, "json", false, "print the report as JSON")
	fs.BoolVar(&offline, "offline", false, "skip DeepSeek API calls")
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(deps.Stderr, "usage: deepseek-agy auth status [--json] [--offline]")
		return 2
	}

	dir, err := resolveConfigDir(deps.Getenv)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "auth status: %v\n", err)
		return 1
	}
	report := authStatusReport{
		KeySource:       config.KeySourceNone,
		ConfigDir:       dir,
		ConfigFile:      config.ConfigFilePath(dir),
		CredentialsFile: config.CredentialsFilePath(dir),
	}

	cfg, err := config.LoadEffective(deps.Getenv)
	if err != nil {
		// The file may exist but be unreadable: report presence from a stat, never by reading.
		if _, statErr := os.Stat(report.CredentialsFile); statErr == nil {
			report.CredentialsPresent = true
		}
		report.Error = err.Error()
		if errors.Is(err, config.ErrInsecureCredentialsPerms) {
			report.Warnings = append(report.Warnings, "credentials.json was not read because its permissions are too open")
			report.Hint = fmt.Sprintf(`chmod 600 %q, or run "deepseek-agy auth login" to rewrite it with 0600`, report.CredentialsFile)
		}
		emitAuthStatus(deps, report, jsonOut)
		return 1
	}

	if creds, hasCreds, credsErr := config.LoadStoredCredentials(dir); credsErr == nil {
		report.CredentialsPresent = hasCreds
		if hasCreds {
			report.CredentialsUpdated = creds.UpdatedAt
		}
	}

	report.KeySource = cfg.KeySource
	report.APIKeyMasked = maskAPIKey(cfg.DeepSeekAPIKey.Raw())
	report.EnvOverridesStored = report.CredentialsPresent &&
		strings.TrimSpace(deps.Getenv("DEEPSEEK_API_KEY")) != ""

	if cfg.DeepSeekAPIKey.IsEmpty() {
		report.Error = "no DeepSeek API key configured"
		report.Hint = missingKeyHint()
		emitAuthStatus(deps, report, jsonOut)
		return 1
	}

	report.OK = true
	if !offline {
		report.Online = true
		client := deps.NewAPI(cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey)
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		models, modelsErr := client.ListModels(ctx)
		if modelsErr != nil {
			report.OK = false
			report.Error = config.RedactSecrets(modelsErr.Error(), cfg.DeepSeekAPIKey)
			report.Hint = `check the key with "deepseek-agy auth login" or retry with --offline`
			emitAuthStatus(deps, report, jsonOut)
			return 1
		}
		report.Models = modelIDs(models)

		if balance, balanceErr := client.GetBalance(ctx); balanceErr != nil {
			report.Warnings = append(report.Warnings,
				"balance unavailable: "+config.RedactSecrets(balanceErr.Error(), cfg.DeepSeekAPIKey))
		} else {
			available := balance.IsAvailable
			report.BalanceAvailable = &available
			report.Balances = balance.BalanceInfos
		}
	}

	emitAuthStatus(deps, report, jsonOut)
	return 0
}

// emitAuthStatus writes the report as JSON or as aligned human-readable lines. Errors and
// hints always go to stderr so `--json` keeps stdout a single decodable document.
func emitAuthStatus(deps authDeps, report authStatusReport, jsonOut bool) {
	if jsonOut {
		enc := json.NewEncoder(deps.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		w := deps.Stdout
		fmt.Fprintf(w, "key source:       %s\n", keySourceLabel(report.KeySource))
		if report.APIKeyMasked == "" {
			fmt.Fprintln(w, "api key:          (none)")
		} else {
			fmt.Fprintf(w, "api key:          %s (masked)\n", report.APIKeyMasked)
		}
		if report.CredentialsPresent {
			updated := report.CredentialsUpdated
			if updated == "" {
				updated = "unknown"
			}
			fmt.Fprintf(w, "credentials file: %s (present, updated %s)\n", report.CredentialsFile, updated)
		} else {
			fmt.Fprintf(w, "credentials file: %s (not found)\n", report.CredentialsFile)
		}
		fmt.Fprintf(w, "config file:      %s\n", report.ConfigFile)
		fmt.Fprintf(w, "config dir:       %s\n", report.ConfigDir)
		if report.EnvOverridesStored {
			fmt.Fprintln(w, "note:             DEEPSEEK_API_KEY is set in this shell and overrides the stored key")
		}
		switch {
		case report.Online:
			if len(report.Models) > 0 {
				fmt.Fprintf(w, "models (%d):      %s\n", len(report.Models), strings.Join(report.Models, ", "))
			}
			if report.BalanceAvailable != nil {
				printBalanceInfo(w, *report.BalanceAvailable, report.Balances)
			}
		case report.OK:
			fmt.Fprintln(w, "online checks:    skipped (--offline)")
		}
		for _, warning := range report.Warnings {
			fmt.Fprintf(w, "warning:          %s\n", warning)
		}
	}

	if report.Error != "" {
		fmt.Fprintf(deps.Stderr, "error: %s\n", report.Error)
	}
	if report.Hint != "" {
		fmt.Fprintf(deps.Stderr, "hint: %s\n", report.Hint)
	}
}

func cmdAuthLogout(args []string, deps authDeps) int {
	deps = deps.withDefaults()

	fs := flag.NewFlagSet("auth logout", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	if code, done := parseFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(deps.Stderr, "usage: deepseek-agy auth logout")
		return 2
	}

	dir, err := resolveConfigDir(deps.Getenv)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "auth logout: %v\n", err)
		return 1
	}

	removed, err := config.DeleteStoredAPIKey(dir)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "auth logout: %v\n", err)
		return 1
	}
	if removed {
		fmt.Fprintf(deps.Stdout, "Removed stored credentials: %s\n", config.CredentialsFilePath(dir))
	} else {
		fmt.Fprintf(deps.Stdout, "No stored credentials to remove (%s).\n", config.CredentialsFilePath(dir))
	}
	if strings.TrimSpace(deps.Getenv("DEEPSEEK_API_KEY")) != "" {
		fmt.Fprintln(deps.Stdout, "note: DEEPSEEK_API_KEY is still set in this shell; unset it to stop using that key.")
	}
	return 0
}
