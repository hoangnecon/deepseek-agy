//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func TestWindowsResolveAppExecutable(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "direct exe path",
			in:   `C:\Users\Alice\AppData\Local\Programs\antigravity\Antigravity.exe`,
			want: `C:\Users\Alice\AppData\Local\Programs\antigravity\Antigravity.exe`,
		},
		{
			name: "uppercase EXE suffix",
			in:   `C:\Apps\ANTIGRAVITY.EXE`,
			want: `C:\Apps\ANTIGRAVITY.EXE`,
		},
		{
			name: "exe with forward slashes and dotdot",
			in:   `D:/Apps/foo/../Antigravity/Antigravity.exe`,
			want: `D:\Apps\Antigravity\Antigravity.exe`,
		},
		{
			name: "install directory without trailing slash",
			in:   `C:\Users\Alice\AppData\Local\Programs\antigravity`,
			want: `C:\Users\Alice\AppData\Local\Programs\antigravity\Antigravity.exe`,
		},
		{
			name: "install directory with trailing slash",
			in:   `C:\Users\Alice\AppData\Local\Programs\Antigravity 2\`,
			want: `C:\Users\Alice\AppData\Local\Programs\Antigravity 2\Antigravity.exe`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveAppExecutable(tc.in); got != tc.want {
				t.Fatalf("resolveAppExecutable(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestWindowsDefaultAntigravityAppPathCandidates(t *testing.T) {
	root := t.TempDir()
	localAppData := filepath.Join(root, "LocalAppData")
	programFiles := filepath.Join(root, "ProgramFiles")
	getenv := getenvMap(map[string]string{
		"LOCALAPPDATA": localAppData,
		"ProgramFiles": programFiles,
	})

	// Fallback when no candidate exists on disk yet.
	wantFallback := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
	if got := config.DefaultAppPathForEnv(getenv); got != wantFallback {
		t.Fatalf("fallback = %q, want %q", got, wantFallback)
	}

	// Lowest-priority candidate found.
	pf2 := filepath.Join(programFiles, "Antigravity 2", "Antigravity.exe")
	if err := os.MkdirAll(filepath.Dir(pf2), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(pf2, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := config.DefaultAppPathForEnv(getenv); got != pf2 {
		t.Fatalf("with ProgramFiles Antigravity 2 = %q, want %q", got, pf2)
	}

	// Higher-priority LOCALAPPDATA\Programs\Antigravity 2 wins over ProgramFiles.
	lad2 := filepath.Join(localAppData, "Programs", "Antigravity 2", "Antigravity.exe")
	if err := os.MkdirAll(filepath.Dir(lad2), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(lad2, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := config.DefaultAppPathForEnv(getenv); got != lad2 {
		t.Fatalf("with LocalAppData Antigravity 2 = %q, want %q", got, lad2)
	}

	// Highest-priority LOCALAPPDATA\Programs\antigravity wins over all others.
	if err := os.MkdirAll(filepath.Dir(wantFallback), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(wantFallback, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := config.DefaultAppPathForEnv(getenv); got != wantFallback {
		t.Fatalf("with primary candidate = %q, want %q", got, wantFallback)
	}

	// defaultAntigravityAppPath delegates to config.DefaultAppPathForEnv(os.Getenv).
	if got, want := defaultAntigravityAppPath(), config.DefaultAppPathForEnv(os.Getenv); got != want {
		t.Fatalf("defaultAntigravityAppPath() = %q, want %q", got, want)
	}
}

func TestWindowsBuildAntigravityEnvCaseInsensitive(t *testing.T) {
	baseURL := "http://127.0.0.1:24181"
	caBundle := `C:\Users\Alice\AppData\Roaming\deepseek-agy\certs\ca-bundle.pem`

	assertNoCaseDuplicates := func(t *testing.T, env []string) {
		t.Helper()
		seen := make(map[string]string, len(env))
		for _, entry := range env {
			k, _, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			low := strings.ToLower(k)
			if low == "" {
				continue // skip Windows per-drive hidden vars like =C:=C:\...
			}
			if prev, dup := seen[low]; dup {
				t.Fatalf("duplicate case-folded env key %q and %q in %v", prev, k, env)
			}
			seen[low] = k
		}
	}

	t.Run("strips mixed-case DEEPSEEK_API_KEY and gateway vars", func(t *testing.T) {
		base := []string{
			`Path=C:\Windows\System32`,
			"deepseek_api_key=sk-lower-secret",
			"DeepSeek_Api_Key=sk-mixed-secret",
			"cloud_code_url=https://stale.example.com",
			"Google_Gemini_Base_Url=https://stale2.example.com",
			"aicode_endpoint_url=https://stale3.example.com",
			`Ssl_Cert_File=C:\stale\ca.pem`,
			"gemini_api_key=",
		}
		got := BuildAntigravityEnv(base, baseURL, caBundle)
		assertNoCaseDuplicates(t, got)

		for _, entry := range got {
			k, v, _ := strings.Cut(entry, "=")
			if strings.EqualFold(k, "DEEPSEEK_API_KEY") {
				t.Fatalf("case-variant DEEPSEEK_API_KEY leaked: %q", entry)
			}
			if strings.Contains(v, "sk-lower-secret") || strings.Contains(v, "sk-mixed-secret") {
				t.Fatalf("secret value leaked in env entry: %q", entry)
			}
		}
		m := envToMap(got)
		if m["CLOUD_CODE_URL"] != baseURL ||
			m["GOOGLE_GEMINI_BASE_URL"] != baseURL ||
			m["AICODE_ENDPOINT_URL"] != baseURL ||
			m["SSL_CERT_FILE"] != caBundle ||
			m["GEMINI_API_KEY"] != config.PlaceholderGeminiAPIKey {
			t.Fatalf("unexpected gateway env: %+v", m)
		}
	})

	t.Run("preserves mixed-case real Gemini_Api_Key without duplicates", func(t *testing.T) {
		base := []string{
			`Path=C:\Windows\System32`,
			"deepseek_api_key=sk-secret",
			"Gemini_Api_Key=AIzaRealWindowsKey",
		}
		got := BuildAntigravityEnv(base, baseURL, caBundle)
		assertNoCaseDuplicates(t, got)
		m := envToMap(got)
		if m["GEMINI_API_KEY"] != "AIzaRealWindowsKey" {
			t.Fatalf("GEMINI_API_KEY = %q, want AIzaRealWindowsKey", m["GEMINI_API_KEY"])
		}
		for _, entry := range got {
			if k, _, _ := strings.Cut(entry, "="); strings.EqualFold(k, "DEEPSEEK_API_KEY") {
				t.Fatalf("DEEPSEEK_API_KEY leaked: %q", entry)
			}
		}
	})
}

func TestWindowsNormalizePathForCompareAndHealthz(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca-bundle.pem")
	if err := os.WriteFile(bundle, []byte("cert"), 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}

	upperForward := strings.ReplaceAll(strings.ToUpper(bundle), `\`, `/`)
	lowerBack := strings.ToLower(bundle)

	n1 := normalizePathForCompare(bundle)
	n2 := normalizePathForCompare(upperForward)
	n3 := normalizePathForCompare(lowerBack)
	if n1 == "" || n1 != n2 || n1 != n3 {
		t.Fatalf("expected identical normalized paths on Windows: n1=%q n2=%q n3=%q", n1, n2, n3)
	}

	// Non-existent paths with different casing and separators also compare equal.
	missingA := `C:\NonExistent\Dir\CA-Bundle.pem`
	missingB := `c:/nonexistent/dir/ca-bundle.pem`
	if normalizePathForCompare(missingA) != normalizePathForCompare(missingB) {
		t.Fatalf("non-existent paths did not fold identically: %q vs %q",
			normalizePathForCompare(missingA), normalizePathForCompare(missingB))
	}

	// CheckHealthz accepts a caBundle differing only by Windows drive/path casing.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(HealthzPayload{
			OK:       true,
			Service:  "deepseek-agy",
			CABundle: upperForward,
		})
	}))
	defer srv.Close()

	ok, err := CheckHealthz(context.Background(), srv.Client(), srv.URL, lowerBack)
	if err != nil || !ok {
		t.Fatalf("expected case-insensitive CheckHealthz match on Windows, got ok=%v err=%v", ok, err)
	}
}

// TestWindowsHelperProcessSleeper is a harmless child-process entrypoint used exclusively by
// TestWindowsIsAntigravityRunning to test native Win32 process detection without touching any
// real desktop application.
func TestWindowsHelperProcessSleeper(t *testing.T) {
	if os.Getenv("DEEPSEEK_AGY_TEST_SLEEPER") != "1" {
		return
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestWindowsIsAntigravityRunning(t *testing.T) {
	// 1. Safe non-existent path must report not running.
	missingExe := filepath.Join(t.TempDir(), "DoesNotExistAntigravity.exe")
	running, err := IsAntigravityRunning(missingExe)
	if err != nil || running {
		t.Fatalf("IsAntigravityRunning(%q) = (%v, %v), want (false, nil)", missingExe, running, err)
	}

	// 2. Current test binary itself must be excluded via selfPID filtering.
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	running, err = IsAntigravityRunning(selfExe)
	if err != nil {
		t.Fatalf("IsAntigravityRunning(selfExe) error: %v", err)
	}
	if running {
		t.Fatalf("IsAntigravityRunning(%q) returned true with no sibling process (selfPID should be skipped)", selfExe)
	}

	// 3. Spawning a harmless child running our own test binary must be detected
	// case-insensitively, then no longer detected once it exits cleanly.
	cmd := exec.Command(selfExe, "-test.run=^TestWindowsHelperProcessSleeper$")
	cmd.Env = append(os.Environ(), "DEEPSEEK_AGY_TEST_SLEEPER=1")
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper child: %v", err)
	}
	t.Cleanup(func() {
		_ = stdinPipe.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	readyCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdoutPipe).ReadString('\n')
		readyCh <- strings.TrimSpace(line)
	}()
	select {
	case line := <-readyCh:
		if line != "ready" {
			t.Fatalf("helper child reported %q, want ready", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for helper child to start")
	}

	running, err = IsAntigravityRunning(selfExe)
	if err != nil || !running {
		t.Fatalf("expected helper child running for %q, got (%v, %v)", selfExe, running, err)
	}
	runningUpper, err := IsAntigravityRunning(strings.ToUpper(selfExe))
	if err != nil || !runningUpper {
		t.Fatalf("expected case-insensitive process match for %q, got (%v, %v)", strings.ToUpper(selfExe), runningUpper, err)
	}

	_ = stdinPipe.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper child exit: %v", err)
	}

	running, err = IsAntigravityRunning(selfExe)
	if err != nil || running {
		t.Fatalf("expected helper child gone after exit, got (%v, %v)", running, err)
	}
}

func TestWindowsDoctorPassesWithLocalCertsAndExe(t *testing.T) {
	tmpDir := t.TempDir()
	certs, _, err := tlsdual.EnsureLocalCerts(filepath.Join(tmpDir, "certs"))
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	fakeExe := filepath.Join(tmpDir, "antigravity", "Antigravity.exe")
	if err := os.MkdirAll(filepath.Dir(fakeExe), 0o755); err != nil {
		t.Fatalf("mkdir fake app: %v", err)
	}
	if err := os.WriteFile(fakeExe, []byte("MZ"), 0o644); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(HealthzPayload{
				OK:       true,
				Service:  "deepseek-agy",
				CABundle: strings.ToUpper(certs.CABundle),
			})
		case "/models":
			_ = json.NewEncoder(w).Encode(deepseek.ModelsResponse{
				Object: "list",
				Data: []deepseek.ModelInfo{
					{ID: deepseek.ModelFlash},
					{ID: deepseek.ModelV4Pro},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	cfg := config.Config{
		Host:            host,
		Port:            port,
		DeepSeekAPIKey:  config.NewSecretString("sk-win-doctor-test"),
		DeepSeekBaseURL: srv.URL,
		ConfigDir:       tmpDir,
		AppPath:         fakeExe,
		IdleWatchdog:    5 * time.Second,
	}

	var out bytes.Buffer
	if err := RunDoctor(context.Background(), cfg, true, &out); err != nil {
		t.Fatalf("RunDoctor failed on Windows: %v\nout=%s", err, out.String())
	}
	var report DoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode doctor JSON: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK report on Windows: %+v", report)
	}
	statuses := make(map[string]string, len(report.Checks))
	for _, c := range report.Checks {
		statuses[c.Name] = c.Status
	}
	for _, name := range []string{"runtime_and_app", "local_certs", "gateway_healthz", "deepseek_api"} {
		if statuses[name] != "ok" {
			t.Fatalf("check %q = %q, want ok (full report: %+v)", name, statuses[name], report)
		}
	}
}

func TestWindowsPrintTerminalScrubNotice(t *testing.T) {
	var buf bytes.Buffer
	printTerminalScrubNotice(&buf)
	out := buf.String()
	for _, want := range []string{
		"PowerShell $PROFILE",
		"$env:CLOUD_CODE_URL",
		"$env:ANTIGRAVITY_RESOLVING_ENVIRONMENT",
		"Remove-Item Env:CLOUD_CODE_URL, Env:GOOGLE_GEMINI_BASE_URL, Env:AICODE_ENDPOINT_URL, Env:SSL_CERT_FILE",
		"deepseek-agy-local",
		"cmd.exe",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("Windows scrub notice missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "~/.zshrc") {
		t.Fatalf("Windows scrub notice should not suggest ~/.zshrc:\n%s", out)
	}
}

func TestWindowsUsageAndLaunchHelp(t *testing.T) {
	var out, errb bytes.Buffer
	if code := runCLI([]string{"--help"}, getenvMap(nil), &out, &errb); code != 0 {
		t.Fatalf("--help exit=%d", code)
	}
	if strings.Contains(out.String(), "/Applications/Antigravity 2.app") {
		t.Fatalf("Windows usage should not hardcode macOS path:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Antigravity.exe") {
		t.Fatalf("Windows usage should reference Antigravity.exe:\n%s", out.String())
	}

	out.Reset()
	errb.Reset()
	_, getenv := newTestConfigDir(t)
	if code := cmdLaunch([]string{"--help"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("launch --help exit=%d stderr=%s", code, errb.String())
	}
	if strings.Contains(errb.String(), "Antigravity 2.app") {
		t.Fatalf("Windows launch --help should not reference Antigravity 2.app:\n%s", errb.String())
	}
	if !strings.Contains(errb.String(), "Antigravity.exe") {
		t.Fatalf("Windows launch --help should mention Antigravity.exe:\n%s", errb.String())
	}
}

func TestWindowsDisableEchoNonConsoleReturnsError(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "not-a-console")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer f.Close()

	if restore, err := disableEcho(f); err == nil {
		if restore != nil {
			restore()
		}
		t.Fatal("expected disableEcho on a regular file to return an error")
	}
}
