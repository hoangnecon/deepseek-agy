package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/passthrough"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
	"github.com/hoangnecon/deepseek-agy/internal/server"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

const (
	appVersion   = "0.1.0"
	specRevision = "2026-12-04"
)

func main() {
	os.Exit(runCLIWithStdin(os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

// runCLI dispatches a subcommand with no stdin. Commands that would prompt see an
// immediately empty reader, so a non-interactive caller can never hang.
func runCLI(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	return runCLIWithStdin(args, getenv, nil, stdout, stderr)
}

// runCLIWithStdin dispatches a subcommand, injecting stdin for interactive commands
// (auth login) so tests can supply a reader that never blocks.
func runCLIWithStdin(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	if getenv == nil {
		getenv = os.Getenv
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "deepseek-agy %s (%s, spec %s)\n", appVersion, runtime.Version(), specRevision)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "serve":
		return cmdServe(rest, getenv, stdout, stderr)
	case "auth":
		return cmdAuth(rest, getenv, stdin, stdout, stderr)
	case "config":
		return cmdConfig(rest, getenv, stdout, stderr)
	case "launch":
		return cmdLaunch(rest, getenv, stdout, stderr)
	case "doctor":
		return cmdDoctor(rest, getenv, stdout, stderr)
	case "smoke":
		return cmdSmoke(rest, getenv, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n\n", sub)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: deepseek-agy <command> [subcommand] [flags]

Commands:
  auth      Store, inspect, or remove the DeepSeek API key (login, status, logout)
  config    Show or change persistent CLI settings (show, set, unset, path)
  serve     Start the dual HTTP/TLS loopback gateway
  launch    Start gateway if needed and launch /Applications/Antigravity 2.app
  doctor    Verify toolchain, local TLS bundle, /healthz, and the DeepSeek API key
  smoke     Run minimal live DeepSeek V4.1 protocol probes (Section 9)
  version   Print version and target spec revision

Run "deepseek-agy auth --help" or "deepseek-agy config --help" for details.`)
}

// missingKeyHint is the single actionable message every command prints when no API key
// is configured, so users are never told only that key material is absent.
func missingKeyHint() string {
	return `no DeepSeek API key found — run "deepseek-agy auth login" or set DEEPSEEK_API_KEY`
}

// printMissingKeyHint prints the login hint when cfg carries no API key and the command is
// not explicitly running in passthrough-only mode (where a key is not required, so the hint
// would be noise next to the real failure).
func printMissingKeyHint(w io.Writer, cfg config.Config) {
	if cfg.AllowPassthroughOnly || !cfg.DeepSeekAPIKey.IsEmpty() {
		return
	}
	fmt.Fprintln(w, "hint: "+missingKeyHint())
}

// reportConfigError prints a configuration load failure and, for the one failure the user
// can repair by hand, adds the remediation. Credentials errors never contain the key.
func reportConfigError(w io.Writer, err error) {
	fmt.Fprintf(w, "config error: %v\n", err)
	if errors.Is(err, config.ErrInsecureCredentialsPerms) {
		fmt.Fprintln(w, `hint: chmod 600 the file named above, or run "deepseek-agy auth login" to rewrite it with 0600`)
	}
}

// parseFlags parses args for a subcommand, treating -h/--help as a clean exit (code 0).
func parseFlags(fs *flag.FlagSet, args []string) (code int, done bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, true
		}
		return 2, true
	}
	return 0, false
}

func cmdServe(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.Host, "host", cfg.Host, "loopback bind host")
	fs.IntVar(&cfg.Port, "port", cfg.Port, "loopback bind port")
	fs.BoolVar(&cfg.EnablePro, "enable-pro", cfg.EnablePro, "enable deepseek-v4-pro")
	fs.BoolVar(&cfg.NoFast, "no-fast", cfg.NoFast, "hide non-thinking deepseek-flash-fast")
	fs.BoolVar(&cfg.AllowPassthroughOnly, "allow-passthrough-only", false, "allow startup without DEEPSEEK_API_KEY")
	if code, done := parseFlags(fs, args); done {
		return code
	}

	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	_, _, stopSrv, waitErr, err := startGatewayServer(ctx, cfg, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "serve failed: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
		printMissingKeyHint(stderr, cfg)
		return 1
	}

	<-ctx.Done()
	stopSrv()
	if err := <-waitErr; err != nil {
		fmt.Fprintf(stderr, "shutdown error: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
		return 1
	}
	return 0
}

func cmdLaunch(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	return cmdLaunchWithDeps(args, getenv, stdout, stderr, LaunchDeps{})
}

// cmdLaunchWithDeps runs `launch` with injectable process and gateway hooks so tests can
// assert the resolved configuration without starting a real gateway or app.
func cmdLaunchWithDeps(args []string, getenv func(string) string, stdout, stderr io.Writer, deps LaunchDeps) int {
	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}

	opts := LaunchOptions{
		Host:      cfg.Host,
		Port:      cfg.Port,
		AppPath:   cfg.AppPath,
		EnablePro: cfg.EnablePro,
		NoFast:    cfg.NoFast,
	}

	fs := flag.NewFlagSet("launch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.Host, "host", opts.Host, "loopback bind host")
	fs.IntVar(&opts.Port, "port", opts.Port, "loopback bind port")
	fs.BoolVar(&opts.EnablePro, "enable-pro", opts.EnablePro, "enable deepseek-v4-pro")
	fs.BoolVar(&opts.NoFast, "no-fast", opts.NoFast, "hide non-thinking deepseek-flash-fast")
	fs.StringVar(&opts.AppPath, "app", opts.AppPath, "path to Antigravity 2.app")
	fs.BoolVar(&opts.Restart, "restart", false, "gracefully quit a running Antigravity 2.app and relaunch it")
	if code, done := parseFlags(fs, args); done {
		return code
	}

	cfg.Host = opts.Host
	cfg.Port = opts.Port
	cfg.EnablePro = opts.EnablePro
	cfg.NoFast = opts.NoFast

	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	deps.Stdout = stdout
	if err := RunLaunch(ctx, opts, cfg, deps); err != nil {
		fmt.Fprintf(stderr, "launch failed: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
		printMissingKeyHint(stderr, cfg)
		return 1
	}
	return 0
}

func cmdDoctor(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}

	var jsonOut bool
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.Host, "host", cfg.Host, "loopback bind host")
	fs.IntVar(&cfg.Port, "port", cfg.Port, "loopback bind port")
	fs.BoolVar(&jsonOut, "json", false, "output JSON report")
	if code, done := parseFlags(fs, args); done {
		return code
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := RunDoctor(ctx, cfg, jsonOut, stdout); err != nil {
		if !jsonOut {
			fmt.Fprintf(stderr, "doctor found issues: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
			printMissingKeyHint(stderr, cfg)
		}
		return 1
	}
	return 0
}

func cmdSmoke(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}

	fs := flag.NewFlagSet("smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&cfg.EnablePro, "enable-pro", cfg.EnablePro, "include deepseek-v4-pro probes")
	if code, done := parseFlags(fs, args); done {
		return code
	}

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "smoke config error: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
		printMissingKeyHint(stderr, cfg)
		return 1
	}

	client := deepseek.NewClient(cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, 2*time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if err := RunSmoke(ctx, client, cfg.EnablePro, stdout); err != nil {
		fmt.Fprintf(stderr, "smoke failed: %s\n", config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey))
		return 1
	}
	return 0
}

func startGatewayServer(
	ctx context.Context,
	cfg config.Config,
	stdout io.Writer,
) (baseURL string, certs tlsdual.CertPaths, stop func(), waitErr <-chan error, err error) {
	if err := cfg.Validate(); err != nil {
		return "", tlsdual.CertPaths{}, nil, nil, err
	}
	certs, tlsCfg, err := tlsdual.EnsureLocalCerts(cfg.CertsDir())
	if err != nil {
		return "", tlsdual.CertPaths{}, nil, nil, fmt.Errorf("ensure local certs: %w", err)
	}

	rawLn, err := net.Listen("tcp", cfg.ListenAddr())
	if err != nil {
		return "", tlsdual.CertPaths{}, nil, nil, fmt.Errorf("listen %s: %w", cfg.ListenAddr(), err)
	}
	dualLn := tlsdual.WrapDualListener(rawLn, tlsCfg)

	actualPort := cfg.Port
	if tcpAddr, ok := rawLn.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}
	cfg.Port = actualPort
	baseURL = "http://" + net.JoinHostPort(cfg.Host, strconv.Itoa(actualPort))

	dsClient := deepseek.NewClient(cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	cache := replay.NewCache(0, 0, 0)
	proxy := passthrough.NewProxy(nil)
	srv := server.New(cfg, certs, dsClient, cache, proxy)
	httpSrv := srv.NewHTTPServer(tlsCfg)

	errCh := make(chan error, 1)
	go func() {
		serr := httpSrv.Serve(dualLn)
		if errors.Is(serr, http.ErrServerClosed) || errors.Is(serr, net.ErrClosed) {
			serr = nil
		}
		errCh <- serr
	}()

	stopFn := func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = dualLn.Close()
	}

	if stdout != nil {
		fastState := "on"
		if cfg.NoFast {
			fastState = "off"
		}
		proState := "off"
		if cfg.EnablePro {
			proState = "on"
		}
		fmt.Fprintf(stdout, "deepseek-agy listening on %s (certs=%s, pro=%s, fast=%s)\n",
			baseURL, strings.TrimSpace(certs.CABundle), proState, fastState)
	}

	_ = ctx
	return baseURL, certs, stopFn, errCh, nil
}
