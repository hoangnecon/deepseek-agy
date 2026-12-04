package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func envToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestBuildAntigravityEnvStripsDeepSeekKeyAndPreservesRealGeminiKey(t *testing.T) {
	baseUnset := []string{
		"PATH=/usr/bin:/bin",
		"DEEPSEEK_API_KEY=sk-top-secret-should-strip",
		"CLOUD_CODE_URL=https://stale.example.com",
	}
	gotUnset := BuildAntigravityEnv(baseUnset, "http://127.0.0.1:24181", "/tmp/ca-bundle.pem")
	mUnset := envToMap(gotUnset)

	if _, exists := mUnset["DEEPSEEK_API_KEY"]; exists {
		t.Fatal("DEEPSEEK_API_KEY must be stripped from Antigravity child env")
	}
	if mUnset["GEMINI_API_KEY"] != "deepseek-agy-local" {
		t.Fatalf("GEMINI_API_KEY = %q, want deepseek-agy-local when unset", mUnset["GEMINI_API_KEY"])
	}
	if mUnset["CLOUD_CODE_URL"] != "http://127.0.0.1:24181" ||
		mUnset["GOOGLE_GEMINI_BASE_URL"] != "http://127.0.0.1:24181" ||
		mUnset["AICODE_ENDPOINT_URL"] != "http://127.0.0.1:24181" ||
		mUnset["SSL_CERT_FILE"] != "/tmp/ca-bundle.pem" {
		t.Fatalf("missing or wrong proxy env vars: %+v", mUnset)
	}

	// Preserve an existing real GEMINI_API_KEY instead of overwriting it.
	baseReal := []string{
		"PATH=/usr/bin",
		"DEEPSEEK_API_KEY=sk-secret",
		"GEMINI_API_KEY=AIzaRealUserGeminiKey",
	}
	gotReal := BuildAntigravityEnv(baseReal, "http://127.0.0.1:24181", "/tmp/ca-bundle.pem")
	mReal := envToMap(gotReal)
	if mReal["GEMINI_API_KEY"] != "AIzaRealUserGeminiKey" {
		t.Fatalf("real GEMINI_API_KEY overwritten: got %q", mReal["GEMINI_API_KEY"])
	}
	if _, exists := mReal["DEEPSEEK_API_KEY"]; exists {
		t.Fatal("DEEPSEEK_API_KEY leaked alongside real GEMINI_API_KEY")
	}

	// Empty GEMINI_API_KEY="" should be filled with placeholder.
	gotEmpty := BuildAntigravityEnv([]string{"GEMINI_API_KEY="}, "http://127.0.0.1:24181", "/tmp/ca-bundle.pem")
	if envToMap(gotEmpty)["GEMINI_API_KEY"] != "deepseek-agy-local" {
		t.Fatalf("empty GEMINI_API_KEY was not populated with placeholder: %v", gotEmpty)
	}
}

func TestLaunchFailsFastOnMismatchedHealthzServiceOrCABundle(t *testing.T) {
	ctx := context.Background()
	wantBundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(wantBundle, []byte("cert"), 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}

	srvWrongService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "agy-byom", "caBundle": wantBundle})
	}))
	defer srvWrongService.Close()

	if running, err := CheckHealthz(ctx, srvWrongService.Client(), srvWrongService.URL, wantBundle); err == nil || running {
		t.Fatalf("expected error on wrong service identity, got running=%v err=%v", running, err)
	}

	srvWrongCA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "deepseek-agy", "caBundle": "/other/ca-bundle.pem"})
	}))
	defer srvWrongCA.Close()

	if running, err := CheckHealthz(ctx, srvWrongCA.Client(), srvWrongCA.URL, wantBundle); err == nil || running {
		t.Fatalf("expected error on mismatched caBundle, got running=%v err=%v", running, err)
	}

	srvMatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "deepseek-agy", "caBundle": wantBundle})
	}))
	defer srvMatch.Close()

	if running, err := CheckHealthz(ctx, srvMatch.Client(), srvMatch.URL, wantBundle); err != nil || !running {
		t.Fatalf("expected matching healthz to pass, got running=%v err=%v", running, err)
	}

	// Offline TCP port must report running=false, err=nil so launch knows to spawn serve.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedURL := "http://" + ln.Addr().String()
	_ = ln.Close()
	if running, err := CheckHealthz(ctx, &http.Client{Timeout: time.Second}, closedURL, wantBundle); err != nil || running {
		t.Fatalf("expected offline port running=false err=nil, got running=%v err=%v", running, err)
	}
}

func TestLaunchFailsFastWhenAntigravityAlreadyRunning(t *testing.T) {
	cfg := config.Config{
		Host:            config.DefaultHost,
		Port:            24181,
		DeepSeekAPIKey:  config.NewSecretString("sk-test"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}
	var out bytes.Buffer
	startCalled := false
	err := RunLaunch(context.Background(), LaunchOptions{
		Host:    "127.0.0.1",
		Port:    24181,
		AppPath: "/Applications/Antigravity 2.app",
	}, cfg, LaunchDeps{
		IsRunning: func(string) (bool, error) { return true, nil },
		StartGateway: func(context.Context, config.Config) (func(), error) {
			startCalled = true
			return func() {}, nil
		},
		StartApp: func(context.Context, string, []string) error {
			t.Fatal("StartApp must not be called when Antigravity is already running")
			return nil
		},
		Stdout: &out,
	})
	if err == nil || !strings.Contains(err.Error(), appQuitShortcut) {
		t.Fatalf("expected fail-fast error instructing %s, got: %v", appQuitShortcut, err)
	}
	if startCalled {
		t.Fatal("gateway must not start if Antigravity is already running")
	}
}

func TestRunLaunchLifecycleStartsStopsGatewayAndScrubsChildEnv(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            port,
		DeepSeekAPIKey:  config.NewSecretString("sk-launch-secret"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}

	var out bytes.Buffer
	var gwStarted, gwStopped, appStarted bool
	var capturedEnv []string
	var capturedExe string

	appPath := "/Applications/Antigravity 2.app"
	wantExe := "/Applications/Antigravity 2.app/Contents/MacOS/Antigravity"
	wantScrub := "unset CLOUD_CODE_URL"
	if runtime.GOOS == "windows" {
		appPath = `C:\Users\Test\AppData\Local\Programs\antigravity\Antigravity.exe`
		wantExe = appPath
		wantScrub = "Remove-Item Env:CLOUD_CODE_URL"
	}

	err = RunLaunch(context.Background(), LaunchOptions{
		Host:    "127.0.0.1",
		Port:    port,
		AppPath: appPath,
	}, cfg, LaunchDeps{
		IsRunning: func(string) (bool, error) { return false, nil },
		StartGateway: func(context.Context, config.Config) (func(), error) {
			gwStarted = true
			return func() { gwStopped = true }, nil
		},
		StartApp: func(_ context.Context, exe string, env []string) error {
			appStarted = true
			capturedExe = exe
			capturedEnv = env
			return nil
		},
		BaseEnv: []string{"PATH=/usr/bin", "DEEPSEEK_API_KEY=sk-launch-secret", "GEMINI_API_KEY=AIzaKeepMe"},
		Stdout:  &out,
	})
	if err != nil {
		t.Fatalf("RunLaunch failed: %v", err)
	}
	if !gwStarted || !appStarted || !gwStopped {
		t.Fatalf("lifecycle flags mismatch: gwStarted=%v appStarted=%v gwStopped=%v", gwStarted, appStarted, gwStopped)
	}
	if capturedExe != wantExe {
		t.Fatalf("capturedExe = %q, want %q", capturedExe, wantExe)
	}
	envMap := envToMap(capturedEnv)
	if _, hasDS := envMap["DEEPSEEK_API_KEY"]; hasDS {
		t.Fatal("DEEPSEEK_API_KEY leaked to Antigravity child env")
	}
	if envMap["GEMINI_API_KEY"] != "AIzaKeepMe" {
		t.Fatalf("expected real GEMINI_API_KEY preserved, got %q", envMap["GEMINI_API_KEY"])
	}
	if envMap["CLOUD_CODE_URL"] != fmt.Sprintf("http://127.0.0.1:%d", port) {
		t.Fatalf("CLOUD_CODE_URL = %q", envMap["CLOUD_CODE_URL"])
	}
	if !strings.Contains(out.String(), wantScrub) {
		t.Fatalf("expected optional terminal scrub notice (%q) in stdout, got: %s", wantScrub, out.String())
	}
}

func TestServeLifecycleAndVersionCommand(t *testing.T) {
	var verOut, verErr bytes.Buffer
	code := runCLI([]string{"version"}, func(string) string { return "" }, &verOut, &verErr)
	if code != 0 || !strings.Contains(verOut.String(), "deepseek-agy") {
		t.Fatalf("version command failed: code=%d out=%q err=%q", code, verOut.String(), verErr.String())
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ephemeral listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfgDir := t.TempDir()
	cfg := config.Config{
		Host:                 "127.0.0.1",
		Port:                 port,
		AllowPassthroughOnly: true,
		DeepSeekBaseURL:      config.DefaultDeepSeekBaseURL,
		ConfigDir:            cfgDir,
		IdleWatchdog:         config.DefaultIdleWatchdog,
	}
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	baseURL, certs, stop, waitErr, err := startGatewayServer(ctx, cfg, &out)
	if err != nil {
		t.Fatalf("startGatewayServer: %v", err)
	}

	ok, hErr := CheckHealthz(ctx, &http.Client{Timeout: 2 * time.Second}, baseURL, certs.CABundle)
	if hErr != nil || !ok {
		t.Fatalf("expected started server healthy, ok=%v err=%v", ok, hErr)
	}

	stop()
	cancel()
	if err := <-waitErr; err != nil {
		t.Fatalf("server shutdown returned error: %v", err)
	}
}

func TestDoctorAndSmokeReportsCoverExpectedProbes(t *testing.T) {
	tmpDir := t.TempDir()
	certs, _, err := tlsdual.EnsureLocalCerts(filepath.Join(tmpDir, "certs"))
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	var gwServer *httptest.Server
	gwServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(HealthzPayload{
				OK:       true,
				Service:  "deepseek-agy",
				CABundle: certs.CABundle,
			})
		case "/models":
			_ = json.NewEncoder(w).Encode(deepseek.ModelsResponse{
				Object: "list",
				Data: []deepseek.ModelInfo{
					{ID: "deepseek-flash", Name: "DeepSeek-V4.1-Flash", ContextWindow: 1048576, MaxOutputTokens: 393216},
					{ID: "deepseek-v4-pro", Name: "DeepSeek-V4-Pro", ContextWindow: 1048576, MaxOutputTokens: 393216},
				},
			})
		case "/v1/models":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
		case "/chat/completions":
			body, _ := io.ReadAll(r.Body)
			var reqMap map[string]any
			_ = json.Unmarshal(body, &reqMap)
			if msgs, ok := reqMap["messages"].([]any); ok {
				for _, rawMsg := range msgs {
					m, _ := rawMsg.(map[string]any)
					if m["role"] == "assistant" && m["tool_calls"] != nil {
						if _, hasRC := m["reasoning_content"]; !hasRC {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API.","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}`))
							return
						}
					}
				}
			}
			if stream, _ := reqMap["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"ok\"}}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_ = json.NewEncoder(w).Encode(deepseek.ChatCompletionResponse{
				ID:    "cmpl_1",
				Model: "deepseek-flash",
				Choices: []deepseek.Choice{{
					Index:        0,
					Message:      deepseek.ResponseMessage{Role: "assistant", Content: "ok"},
					FinishReason: "stop",
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gwServer.Close()

	// Extract mock gateway host/port for RunDoctor.
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(gwServer.URL, "http://"))
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	cfg := config.Config{
		Host:            host,
		Port:            port,
		DeepSeekAPIKey:  config.NewSecretString("sk-doctor-secret-999"),
		DeepSeekBaseURL: gwServer.URL,
		ConfigDir:       tmpDir,
		EnablePro:       true,
		IdleWatchdog:    5 * time.Second,
	}

	var docOut bytes.Buffer
	if err := RunDoctor(context.Background(), cfg, true, &docOut); err != nil {
		t.Fatalf("RunDoctor failed: %v\nout=%s", err, docOut.String())
	}
	if strings.Contains(docOut.String(), "sk-doctor-secret-999") {
		t.Fatalf("doctor output leaked API key: %s", docOut.String())
	}
	var report DoctorReport
	if err := json.Unmarshal(docOut.Bytes(), &report); err != nil {
		t.Fatalf("decode doctor JSON: %v\nraw=%s", err, docOut.String())
	}
	if !report.OK || len(report.Checks) < 4 {
		t.Fatalf("unexpected doctor report: %+v", report)
	}

	// Verify RunSmoke runs all 7 Section 9 probes cleanly.
	var probeHits atomic.Int32
	smokeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		gwServer.Config.Handler.ServeHTTP(w, r)
	}))
	defer smokeSrv.Close()

	dsClient := deepseek.NewClient(smokeSrv.URL, config.NewSecretString("sk-smoke-secret-777"), 5*time.Second)
	var smokeOut bytes.Buffer
	if err := RunSmoke(context.Background(), dsClient, true, &smokeOut); err != nil {
		t.Fatalf("RunSmoke failed: %v\nout=%s", err, smokeOut.String())
	}
	if strings.Contains(smokeOut.String(), "sk-smoke-secret-777") {
		t.Fatalf("smoke output leaked API key: %s", smokeOut.String())
	}
	for i := 1; i <= 7; i++ {
		marker := fmt.Sprintf("[%d]", i)
		if !strings.Contains(smokeOut.String(), marker) {
			t.Fatalf("smoke report missing probe %s:\n%s", marker, smokeOut.String())
		}
	}
	if probeHits.Load() < 10 {
		t.Fatalf("expected >= 10 HTTP probe calls across 7 probes, got %d", probeHits.Load())
	}
}

// ---------------------------------------------------------------------------
// auth / config CLI tests
// ---------------------------------------------------------------------------

const testAPIKey = "sk-test-0123456789abcdef"

func getenvMap(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

func boolPtr(v bool) *bool { return &v }

// newTestConfigDir isolates every command under test from the developer's real
// configuration directory, so a test can never read or overwrite live credentials.
func newTestConfigDir(t *testing.T) (string, func(string) string) {
	t.Helper()
	dir := t.TempDir()
	return dir, getenvMap(map[string]string{"DEEPSEEK_AGY_CONFIG_DIR": dir})
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("close ephemeral listener: %v", err)
	}
	return port
}

func writeFakeAppBundle(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		appDir := filepath.Join(dir, name)
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatalf("create fake app dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(appDir, "Antigravity.exe"), []byte("MZ"), 0o755); err != nil {
			t.Fatalf("write fake app executable: %v", err)
		}
		return appDir
	}
	bundle := filepath.Join(dir, name+".app")
	binDir := filepath.Join(bundle, "Contents", "MacOS")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("create fake app bundle: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "Antigravity"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake app executable: %v", err)
	}
	return bundle
}

// newDeepSeekStub serves GET /models and GET /user/balance. Requests must carry wantKey as
// a bearer token unless failMessage is set, in which case every request fails with HTTP 401
// and that message, which lets a test prove error text is redacted before display.
func newDeepSeekStub(t *testing.T, wantKey string, models []string, balance *deepseek.BalanceResponse, failMessage string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMessage != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": failMessage, "type": "authentication_error"},
			})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "invalid api key", "type": "authentication_error"},
			})
			return
		}
		switch r.URL.Path {
		case "/models":
			data := make([]deepseek.ModelInfo, 0, len(models))
			for _, id := range models {
				data = append(data, deepseek.ModelInfo{ID: id})
			}
			_ = json.NewEncoder(w).Encode(deepseek.ModelsResponse{Object: "list", Data: data})
		case "/user/balance":
			if balance == nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(balance)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// stubAuthFactory points the production DeepSeek client at a test server.
func stubAuthFactory(srv *httptest.Server) func(string, config.SecretString) authAPI {
	return func(_ string, key config.SecretString) authAPI {
		return deepseek.NewClient(srv.URL, key, 5*time.Second)
	}
}

// failingAuthAPI returns a fixed error from both endpoints.
type failingAuthAPI struct{ err error }

func (f failingAuthAPI) ListModels(context.Context) (*deepseek.ModelsResponse, error) {
	return nil, f.err
}

func (f failingAuthAPI) GetBalance(context.Context) (*deepseek.BalanceResponse, error) {
	return nil, f.err
}

func TestMaskAPIKeyNeverRevealsFullKey(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"short", "short", "*****"},
		{"typical", testAPIKey, "sk-t...cdef"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := maskAPIKey(tc.in)
			if got != tc.want {
				t.Fatalf("maskAPIKey(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.in != "" && got == tc.in {
				t.Fatalf("maskAPIKey(%q) returned the input unchanged", tc.in)
			}
		})
	}
}

func TestAuthLoginPromptVerifiesAndStoresKey(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	var modelHits int32
	balance := &deepseek.BalanceResponse{
		IsAvailable:  true,
		BalanceInfos: []deepseek.BalanceInfo{{Currency: "CNY", TotalBalance: "1.95", GrantedBalance: "0.00", ToppedUpBalance: "1.95"}},
	}
	srv := newDeepSeekStub(t, testAPIKey, []string{"deepseek-flash", "deepseek-v4-pro"}, balance, "")
	inner := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			atomic.AddInt32(&modelHits, 1)
		}
		inner.ServeHTTP(w, r)
	})

	var out, errb bytes.Buffer
	prompted := false
	code := cmdAuthWithDeps([]string{"login"}, authDeps{
		Getenv: getenv,
		Stdout: &out,
		Stderr: &errb,
		ReadSecret: func(prompt string) (string, error) {
			prompted = true
			if !strings.Contains(prompt, "API key") {
				t.Errorf("prompt %q does not mention the API key", prompt)
			}
			return testAPIKey, nil
		},
		NewAPI: stubAuthFactory(srv),
	})
	if code != 0 {
		t.Fatalf("auth login exit=%d stderr=%s", code, errb.String())
	}
	if !prompted {
		t.Fatal("expected the interactive prompt to be used when neither --key nor --stdin is passed")
	}
	if modelHits != 1 {
		t.Fatalf("expected exactly one verification call to GET /models, got %d", modelHits)
	}

	creds, ok, err := config.LoadStoredCredentials(dir)
	if err != nil || !ok {
		t.Fatalf("credentials not stored: ok=%v err=%v", ok, err)
	}
	if creds.DeepSeekAPIKey != testAPIKey {
		t.Fatalf("stored key mismatch")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(config.CredentialsFilePath(dir))
		if err != nil {
			t.Fatalf("stat credentials: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("credentials.json mode = %04o, want 0600", perm)
		}
	}

	combined := out.String() + errb.String()
	if strings.Contains(combined, testAPIKey) {
		t.Fatalf("login output leaked the raw API key:\n%s", combined)
	}
	wants := []string{"sk-t...cdef", "2 models", "CNY 1.95"}
	if runtime.GOOS != "windows" {
		wants = append(wants, "mode 0600")
	}
	for _, want := range wants {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("login output missing %q:\n%s", want, out.String())
		}
	}
}

func TestAuthLoginRejectsInvalidKeyWithoutSaving(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	srv := newDeepSeekStub(t, testAPIKey, nil, nil, "the key "+testAPIKey+" is invalid")

	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"login", "--key", testAPIKey}, authDeps{
		Getenv: getenv,
		Stdout: &out,
		Stderr: &errb,
		NewAPI: stubAuthFactory(srv),
	})
	if code == 0 {
		t.Fatalf("expected a non-zero exit for a rejected key, stdout=%s", out.String())
	}
	if _, err := os.Stat(config.CredentialsFilePath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected key must not be written to disk, stat err=%v", err)
	}
	for _, want := range []string{"verification failed", "platform.deepseek.com", "--no-verify"} {
		if !strings.Contains(errb.String(), want) {
			t.Fatalf("stderr missing %q:\n%s", want, errb.String())
		}
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("rejected-key error leaked the key:\n%s", out.String()+errb.String())
	}
}

func TestAuthLoginInputModesAndValidation(t *testing.T) {
	t.Run("stdin trims trailing newline", func(t *testing.T) {
		dir, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "--stdin", "--no-verify"}, authDeps{
			Getenv: getenv,
			Stdin:  strings.NewReader(testAPIKey + "\r\n"),
			Stdout: &out,
			Stderr: &errb,
			NewAPI: func(string, config.SecretString) authAPI {
				t.Fatal("--no-verify must not call the DeepSeek API")
				return nil
			},
		})
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
		creds, ok, err := config.LoadStoredCredentials(dir)
		if err != nil || !ok || creds.DeepSeekAPIKey != testAPIKey {
			t.Fatalf("stored key mismatch: ok=%v err=%v key=%q", ok, err, creds.DeepSeekAPIKey)
		}
		if !strings.Contains(out.String(), "without verification") {
			t.Fatalf("expected a --no-verify notice, got: %s", out.String())
		}
	})

	t.Run("key flag", func(t *testing.T) {
		dir, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "--key", testAPIKey, "--no-verify"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
		if _, err := os.Stat(config.CredentialsFilePath(dir)); err != nil {
			t.Fatalf("credentials not written: %v", err)
		}
	})

	t.Run("flags conflict", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "--key", testAPIKey, "--stdin"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code != 2 || !strings.Contains(errb.String(), "only one of") {
			t.Fatalf("exit=%d stderr=%s, want exit 2 and a conflict message", code, errb.String())
		}
	})

	t.Run("empty key flag", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "--key", ""}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code != 2 || !strings.Contains(errb.String(), "must not be empty") {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
	})

	t.Run("empty stdin", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "--stdin"}, authDeps{
			Getenv: getenv, Stdin: strings.NewReader("\n"), Stdout: &out, Stderr: &errb,
		})
		if code == 0 {
			t.Fatalf("expected a non-zero exit for empty stdin, stdout=%s", out.String())
		}
	})

	t.Run("empty prompt answer", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
			ReadSecret: func(string) (string, error) { return "   ", nil },
		})
		if code == 0 {
			t.Fatalf("expected a non-zero exit for an empty prompt answer")
		}
	})

	t.Run("unexpected positional argument", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"login", "extra"}, authDeps{Getenv: getenv, Stdout: &out, Stderr: &errb})
		if code != 2 {
			t.Fatalf("exit=%d, want 2", code)
		}
	})
}

func TestAuthLoginWarnsWhenEnvVarTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	getenv := getenvMap(map[string]string{
		"DEEPSEEK_AGY_CONFIG_DIR": dir,
		"DEEPSEEK_API_KEY":        testAPIKey,
	})
	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"login", "--key", testAPIKey, "--no-verify"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb,
	})
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "takes precedence over credentials.json") {
		t.Fatalf("expected an env-precedence note, got:\n%s", out.String())
	}
}

func TestAuthStatusKeySources(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		_, getenv := newTestConfigDir(t)
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"status", "--offline", "--json"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code == 0 {
			t.Fatalf("status without a key must exit non-zero, stdout=%s", out.String())
		}
		var report authStatusReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("decode status JSON: %v\nraw=%s", err, out.String())
		}
		if report.OK || report.KeySource != config.KeySourceNone {
			t.Fatalf("unexpected report: %+v", report)
		}
		if !strings.Contains(errb.String(), `auth login`) {
			t.Fatalf("missing actionable hint in stderr: %s", errb.String())
		}
	})

	t.Run("env", func(t *testing.T) {
		dir := t.TempDir()
		getenv := getenvMap(map[string]string{
			"DEEPSEEK_AGY_CONFIG_DIR": dir,
			"DEEPSEEK_API_KEY":        testAPIKey,
		})
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"status", "--offline", "--json"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
		var report authStatusReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("decode status JSON: %v", err)
		}
		if report.KeySource != config.KeySourceEnv || report.APIKeyMasked != "sk-t...cdef" {
			t.Fatalf("unexpected report: %+v", report)
		}
		if report.CredentialsPresent {
			t.Fatalf("no credentials file should exist: %+v", report)
		}
		if report.Online {
			t.Fatal("--offline must not set online=true")
		}
	})

	t.Run("file", func(t *testing.T) {
		dir, getenv := newTestConfigDir(t)
		if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
			t.Fatalf("save stored key: %v", err)
		}
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"status", "--offline"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
			NewAPI: func(string, config.SecretString) authAPI {
				t.Fatal("--offline must not call the DeepSeek API")
				return nil
			},
		})
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
		for _, want := range []string{"file (credentials.json)", "sk-t...cdef", "skipped (--offline)"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("status output missing %q:\n%s", want, out.String())
			}
		}
		if strings.Contains(out.String(), testAPIKey) {
			t.Fatalf("status leaked the raw key:\n%s", out.String())
		}
	})

	t.Run("file plus env override", func(t *testing.T) {
		dir := t.TempDir()
		if err := config.SaveStoredAPIKey(dir, config.NewSecretString("sk-stored-0123456789")); err != nil {
			t.Fatalf("save stored key: %v", err)
		}
		getenv := getenvMap(map[string]string{
			"DEEPSEEK_AGY_CONFIG_DIR": dir,
			"DEEPSEEK_API_KEY":        testAPIKey,
		})
		var out, errb bytes.Buffer
		code := cmdAuthWithDeps([]string{"status", "--offline", "--json"}, authDeps{
			Getenv: getenv, Stdout: &out, Stderr: &errb,
		})
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, errb.String())
		}
		var report authStatusReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("decode status JSON: %v", err)
		}
		if report.KeySource != config.KeySourceEnv || !report.EnvOverridesStored {
			t.Fatalf("expected env source with a stored-key override note: %+v", report)
		}
	})
}

func TestAuthStatusOnlineReportsModelsAndBalance(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	balance := &deepseek.BalanceResponse{
		IsAvailable:  true,
		BalanceInfos: []deepseek.BalanceInfo{{Currency: "CNY", TotalBalance: "1.95", GrantedBalance: "0.00", ToppedUpBalance: "1.95"}},
	}
	srv := newDeepSeekStub(t, testAPIKey, []string{"deepseek-flash", "deepseek-v4-pro"}, balance, "")

	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"status", "--json"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb, NewAPI: stubAuthFactory(srv),
	})
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errb.String())
	}
	var report authStatusReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode status JSON: %v\nraw=%s", err, out.String())
	}
	if !report.OK || !report.Online {
		t.Fatalf("expected a healthy online report: %+v", report)
	}
	if len(report.Models) != 2 || report.Models[0] != "deepseek-flash" || report.Models[1] != "deepseek-v4-pro" {
		t.Fatalf("models = %v", report.Models)
	}
	if report.BalanceAvailable == nil || !*report.BalanceAvailable {
		t.Fatalf("balanceAvailable = %v", report.BalanceAvailable)
	}
	if len(report.Balances) != 1 || report.Balances[0].TotalBalance != "1.95" {
		t.Fatalf("balances = %+v", report.Balances)
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("status leaked the raw key")
	}

	out.Reset()
	errb.Reset()
	code = cmdAuthWithDeps([]string{"status"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb, NewAPI: stubAuthFactory(srv),
	})
	if code != 0 {
		t.Fatalf("text status exit=%d stderr=%s", code, errb.String())
	}
	for _, want := range []string{"models (2)", "CNY 1.95", "granted 0.00"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status output missing %q:\n%s", want, out.String())
		}
	}
}

func TestAuthStatusWarnsWhenBalanceEndpointFails(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	srv := newDeepSeekStub(t, testAPIKey, []string{"deepseek-flash"}, nil, "")

	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"status", "--json"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb, NewAPI: stubAuthFactory(srv),
	})
	if code != 0 {
		t.Fatalf("a failing balance endpoint must not fail status: exit=%d stderr=%s", code, errb.String())
	}
	var report authStatusReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode status JSON: %v", err)
	}
	if len(report.Warnings) == 0 || !strings.Contains(report.Warnings[0], "balance unavailable") {
		t.Fatalf("expected a balance warning: %+v", report)
	}
	if report.BalanceAvailable != nil {
		t.Fatalf("balanceAvailable should be unset when the balance call fails: %+v", report)
	}
}

func TestAuthStatusRedactsUpstreamErrorText(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	srv := newDeepSeekStub(t, testAPIKey, nil, nil, "credential "+testAPIKey+" rejected")

	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"status", "--json"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb, NewAPI: stubAuthFactory(srv),
	})
	if code == 0 {
		t.Fatalf("a rejected key must fail status, stdout=%s", out.String())
	}
	combined := out.String() + errb.String()
	if strings.Contains(combined, testAPIKey) {
		t.Fatalf("upstream error text leaked the key:\n%s", combined)
	}
	if !strings.Contains(combined, "check the key") {
		t.Fatalf("expected an actionable hint, got:\n%s", combined)
	}
}

func TestAuthStatusSurfacesInsecureCredentialsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	dir, getenv := newTestConfigDir(t)
	path := config.CredentialsFilePath(dir)
	body := []byte(`{"deepseek_api_key":"` + testAPIKey + `"}` + "\n")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write insecure credentials: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod credentials: %v", err)
	}

	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"status", "--offline", "--json"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb,
	})
	if code == 0 {
		t.Fatalf("status must refuse insecure credentials, stdout=%s", out.String())
	}
	for _, want := range []string{"chmod 600", "auth login", path} {
		if !strings.Contains(errb.String(), want) {
			t.Fatalf("stderr missing %q:\n%s", want, errb.String())
		}
	}
	var report authStatusReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout must stay valid JSON: %v\nraw=%s", err, out.String())
	}
	if report.OK || report.Error == "" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !report.CredentialsPresent {
		t.Fatalf("an unreadable credentials.json must still be reported as present: %+v", report)
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("insecure-permissions report leaked the key")
	}

	// auth login is the documented repair path: it rewrites the file with 0600.
	out.Reset()
	errb.Reset()
	code = cmdAuthWithDeps([]string{"login", "--key", testAPIKey, "--no-verify"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb,
	})
	if code != 0 {
		t.Fatalf("auth login could not repair permissions: exit=%d stderr=%s", code, errb.String())
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat credentials: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("credentials.json mode after repair = %04o, want 0600", perm)
	}
}

func TestAuthLogoutRemovesStoredKey(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}

	var out, errb bytes.Buffer
	if code := cmdAuthWithDeps([]string{"logout"}, authDeps{Getenv: getenv, Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("logout exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "Removed stored credentials") {
		t.Fatalf("unexpected logout output: %s", out.String())
	}
	if _, err := os.Stat(config.CredentialsFilePath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials.json still present after logout, err=%v", err)
	}

	out.Reset()
	errb.Reset()
	if code := cmdAuthWithDeps([]string{"logout"}, authDeps{Getenv: getenv, Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("second logout exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "No stored credentials") {
		t.Fatalf("second logout output: %s", out.String())
	}

	// A still-exported environment variable keeps working after logout: say so.
	envGetenv := getenvMap(map[string]string{
		"DEEPSEEK_AGY_CONFIG_DIR": dir,
		"DEEPSEEK_API_KEY":        testAPIKey,
	})
	out.Reset()
	errb.Reset()
	if code := cmdAuthWithDeps([]string{"logout"}, authDeps{Getenv: envGetenv, Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("logout with env key exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "still set in this shell") {
		t.Fatalf("logout did not warn about the env var: %s", out.String())
	}
}

func TestAuthUsageAndDispatch(t *testing.T) {
	var out, errb bytes.Buffer
	if code := cmdAuth([]string{"--help"}, getenvMap(nil), strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("auth --help exit=%d", code)
	}
	for _, want := range []string{"Subcommands", "login", "status", "logout"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("auth help missing %q:\n%s", want, out.String())
		}
	}

	errb.Reset()
	if code := cmdAuth(nil, getenvMap(nil), strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("auth with no subcommand exit=%d, want 2", code)
	}

	errb.Reset()
	if code := cmdAuth([]string{"bogus"}, getenvMap(nil), strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("unknown auth subcommand exit=%d, want 2", code)
	}
	if !strings.Contains(errb.String(), "unknown auth subcommand") {
		t.Fatalf("stderr missing unknown-subcommand message: %s", errb.String())
	}

	errb.Reset()
	if code := cmdAuthWithDeps([]string{"status", "extra"}, authDeps{Getenv: getenvMap(nil)}); code != 2 {
		t.Fatalf("auth status with a positional argument exit=%d, want 2", code)
	}
}

func TestRunCLIDispatchesAuthLoginFromStdin(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	var out, errb bytes.Buffer
	code := runCLIWithStdin([]string{"auth", "login", "--stdin", "--no-verify"},
		getenv, strings.NewReader(testAPIKey+"\n"), &out, &errb)
	if code != 0 {
		t.Fatalf("runCLI auth login exit=%d stderr=%s", code, errb.String())
	}
	creds, ok, err := config.LoadStoredCredentials(dir)
	if err != nil || !ok || creds.DeepSeekAPIKey != testAPIKey {
		t.Fatalf("credentials not stored through runCLI: ok=%v err=%v", ok, err)
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("runCLI auth login leaked the key")
	}
}

func TestConfigShowReportsEffectiveValuesWithoutSecrets(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	appPath := "/Applications/Antigravity 2.app"
	stored := config.StoredConfig{
		Host:      "::1",
		Port:      30303,
		EnablePro: boolPtr(true),
		NoFast:    boolPtr(true),
		AppPath:   appPath,
	}
	if err := config.SaveStoredConfig(dir, stored); err != nil {
		t.Fatalf("save stored config: %v", err)
	}
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}

	var out, errb bytes.Buffer
	if code := cmdConfig([]string{"show", "--json"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("config show exit=%d stderr=%s", code, errb.String())
	}
	var show configShow
	if err := json.Unmarshal(out.Bytes(), &show); err != nil {
		t.Fatalf("decode config show JSON: %v\nraw=%s", err, out.String())
	}
	if show.Host != "::1" || show.Port != 30303 || !show.EnablePro || !show.NoFast || show.AppPath != appPath {
		t.Fatalf("unexpected effective config: %+v", show)
	}
	if show.KeySource != config.KeySourceFile {
		t.Fatalf("keySource = %q", show.KeySource)
	}
	if show.ConfigDir != dir ||
		show.ConfigFile != config.ConfigFilePath(dir) ||
		show.CredentialsFile != config.CredentialsFilePath(dir) ||
		show.CertsDir != filepath.Join(dir, "certs") {
		t.Fatalf("paths wrong: %+v", show)
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("config show leaked the raw key")
	}

	out.Reset()
	errb.Reset()
	if code := cmdConfig([]string{"show"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("text config show exit=%d stderr=%s", code, errb.String())
	}
	for _, want := range []string{
		"port:             30303",
		"enable-pro:       true",
		"app-path:         " + appPath,
		"key source:       file (credentials.json)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("config show missing %q:\n%s", want, out.String())
		}
	}
}

func TestConfigSetAndUnsetRoundTrip(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return cmdConfig(args, getenv, &out, &errb)
	}

	for _, args := range [][]string{
		{"set", "host", "127.0.0.1"},
		{"set", "port", "25000"},
		{"set", "enable-pro", "yes"},
		{"set", "no-fast", "off"},
		{"set", "app-path", "/Applications/Antigravity 2.app"},
	} {
		if code := run(args...); code != 0 {
			t.Fatalf("config %v exit=%d stderr=%s", args, code, errb.String())
		}
	}

	stored, ok, err := config.LoadStoredConfig(dir)
	if err != nil || !ok {
		t.Fatalf("load stored config: ok=%v err=%v", ok, err)
	}
	if stored.Host != "127.0.0.1" || stored.Port != 25000 || stored.AppPath != "/Applications/Antigravity 2.app" {
		t.Fatalf("unexpected stored config: %+v", stored)
	}
	if stored.EnablePro == nil || !*stored.EnablePro {
		t.Fatalf("enable-pro not stored as true: %+v", stored.EnablePro)
	}
	if stored.NoFast == nil || *stored.NoFast {
		t.Fatalf("no-fast not stored as false: %+v", stored.NoFast)
	}

	before, err := os.ReadFile(config.ConfigFilePath(dir))
	if err != nil {
		t.Fatalf("read config file: %v", err)
	}
	for _, args := range [][]string{
		{"set", "host", "example.com"},
		{"set", "host", "127.0.0.1:24181"},
		{"set", "port", "0"},
		{"set", "port", "70000"},
		{"set", "port", "abc"},
		{"set", "enable-pro", "maybe"},
		{"set", "app-path", "  "},
		{"set", "bogus", "x"},
		{"set", "host"},
	} {
		if code := run(args...); code != 2 {
			t.Fatalf("config %v exit=%d, want 2 (stderr=%s)", args, code, errb.String())
		}
	}
	after, err := os.ReadFile(config.ConfigFilePath(dir))
	if err != nil {
		t.Fatalf("read config file: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("an invalid config set modified config.json:\nbefore=%s\nafter=%s", before, after)
	}

	// A shell variable wins over the stored value; say so instead of pretending otherwise.
	envGetenv := getenvMap(map[string]string{
		"DEEPSEEK_AGY_CONFIG_DIR": dir,
		"DEEPSEEK_AGY_PORT":       "25001",
	})
	out.Reset()
	errb.Reset()
	if code := cmdConfig([]string{"set", "port", "25000"}, envGetenv, &out, &errb); code != 0 {
		t.Fatalf("config set with env override exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "DEEPSEEK_AGY_PORT") {
		t.Fatalf("expected an env-override note, got:\n%s", out.String())
	}

	if code := run("unset", "port"); code != 0 {
		t.Fatalf("unset port exit=%d stderr=%s", code, errb.String())
	}
	stored, _, err = config.LoadStoredConfig(dir)
	if err != nil {
		t.Fatalf("reload stored config: %v", err)
	}
	if stored.Port != 0 {
		t.Fatalf("port not cleared: %+v", stored)
	}
	if code := run("unset", "enable-pro"); code != 0 {
		t.Fatalf("unset enable-pro exit=%d stderr=%s", code, errb.String())
	}
	stored, _, err = config.LoadStoredConfig(dir)
	if err != nil {
		t.Fatalf("reload stored config: %v", err)
	}
	if stored.EnablePro != nil {
		t.Fatalf("enable-pro not cleared: %+v", stored.EnablePro)
	}
	if stored.Host != "127.0.0.1" {
		t.Fatalf("unset cleared an unrelated field: %+v", stored)
	}

	if code := run("unset", "bogus"); code != 2 {
		t.Fatalf("unset bogus exit=%d, want 2", code)
	}
	if code := run("unset", "port", "extra"); code != 2 {
		t.Fatalf("unset with extra args exit=%d, want 2", code)
	}
}

func TestConfigUnsetWithoutStoredFileIsANoop(t *testing.T) {
	_, getenv := newTestConfigDir(t)
	var out, errb bytes.Buffer
	if code := cmdConfig([]string{"unset", "port"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "nothing to unset") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestConfigPathAndUsage(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	var out, errb bytes.Buffer
	if code := cmdConfig([]string{"path"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("config path exit=%d stderr=%s", code, errb.String())
	}
	for _, want := range []string{
		dir,
		config.ConfigFilePath(dir),
		config.CredentialsFilePath(dir),
		filepath.Join(dir, "certs"),
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("config path missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if code := cmdConfig([]string{"--help"}, getenv, &out, &errb); code != 0 {
		t.Fatalf("config --help exit=%d", code)
	}
	for _, want := range []string{"Subcommands", "show", "set", "unset", "path"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("config help missing %q:\n%s", want, out.String())
		}
	}

	errb.Reset()
	if code := cmdConfig(nil, getenv, &out, &errb); code != 2 {
		t.Fatalf("config with no subcommand exit=%d, want 2", code)
	}
	errb.Reset()
	if code := cmdConfig([]string{"bogus"}, getenv, &out, &errb); code != 2 {
		t.Fatalf("unknown config subcommand exit=%d, want 2", code)
	}
	errb.Reset()
	if code := cmdConfig([]string{"show", "extra"}, getenv, &out, &errb); code != 2 {
		t.Fatalf("config show with a positional argument exit=%d, want 2", code)
	}
}

func TestLaunchRestartQuitsGracefullyThenLaunches(t *testing.T) {
	port := freePort(t)
	appPath := "/Applications/Antigravity 2.app"
	wantExe := "/Applications/Antigravity 2.app/Contents/MacOS/Antigravity"
	if runtime.GOOS == "windows" {
		appPath = `C:\Users\Test\AppData\Local\Programs\antigravity\Antigravity.exe`
		wantExe = appPath
	}
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            port,
		DeepSeekAPIKey:  config.NewSecretString("sk-restart-secret"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		AppPath:         appPath,
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}
	var out bytes.Buffer
	running := true
	quitCalls := 0
	appStarted := false

	err := RunLaunch(context.Background(), LaunchOptions{
		Host:    "127.0.0.1",
		Port:    port,
		AppPath: appPath,
		Restart: true,
	}, cfg, LaunchDeps{
		IsRunning: func(string) (bool, error) { return running, nil },
		QuitApp: func(_ context.Context, appExe string) error {
			quitCalls++
			if appExe != wantExe {
				t.Errorf("QuitApp got exe %q, want %q", appExe, wantExe)
			}
			running = false
			return nil
		},
		StartGateway: func(context.Context, config.Config) (func(), error) { return func() {}, nil },
		StartApp: func(context.Context, string, []string) error {
			appStarted = true
			return nil
		},
		BaseEnv: []string{"PATH=/usr/bin"},
		Stdout:  &out,
	})
	if err != nil {
		t.Fatalf("RunLaunch --restart failed: %v\nout=%s", err, out.String())
	}
	if quitCalls != 1 {
		t.Fatalf("QuitApp called %d times, want 1", quitCalls)
	}
	if !appStarted {
		t.Fatal("Antigravity was not relaunched after the graceful quit")
	}
	for _, want := range []string{"graceful quit", "relaunching"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("launch output missing %q:\n%s", want, out.String())
		}
	}
}

func TestLaunchRestartFailsWhenAppNeverExits(t *testing.T) {
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            freePort(t),
		DeepSeekAPIKey:  config.NewSecretString("sk-restart-secret"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}
	var out bytes.Buffer
	quitCalls := 0

	err := RunLaunch(context.Background(), LaunchOptions{
		AppPath: "/Applications/Antigravity 2.app",
		Restart: true,
	}, cfg, LaunchDeps{
		IsRunning:      func(string) (bool, error) { return true, nil },
		AppExitTimeout: 150 * time.Millisecond,
		QuitApp: func(context.Context, string) error {
			quitCalls++
			return nil
		},
		StartGateway: func(context.Context, config.Config) (func(), error) { return func() {}, nil },
		StartApp: func(context.Context, string, []string) error {
			t.Fatal("StartApp must not run while the previous instance is still alive")
			return nil
		},
		Stdout: &out,
	})
	if err == nil || !strings.Contains(err.Error(), "did not exit") {
		t.Fatalf("expected a timeout error, got: %v", err)
	}
	if !strings.Contains(err.Error(), appQuitShortcut) {
		t.Fatalf("timeout error must tell the user how to quit manually (%s): %v", appQuitShortcut, err)
	}
	if quitCalls != 1 {
		t.Fatalf("QuitApp called %d times, want 1", quitCalls)
	}
}

func TestLaunchUsesStoredKeyAndConfiguredAppPath(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	appPath := writeFakeAppBundle(t, dir, "Antigravity 2")
	port := freePort(t)
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	if err := config.SaveStoredConfig(dir, config.StoredConfig{Port: port, AppPath: appPath}); err != nil {
		t.Fatalf("save stored config: %v", err)
	}

	var out, errb bytes.Buffer
	var gotCfg config.Config
	var gotExe string
	code := cmdLaunchWithDeps(nil, getenv, &out, &errb, LaunchDeps{
		IsRunning: func(string) (bool, error) { return false, nil },
		StartGateway: func(_ context.Context, c config.Config) (func(), error) {
			gotCfg = c
			return func() {}, nil
		},
		StartApp: func(_ context.Context, exe string, _ []string) error {
			gotExe = exe
			return nil
		},
		BaseEnv: []string{"PATH=/usr/bin"},
	})
	if code != 0 {
		t.Fatalf("launch exit=%d stderr=%s", code, errb.String())
	}
	if gotCfg.DeepSeekAPIKey.Raw() != testAPIKey {
		t.Fatalf("launch did not use the stored API key (keySource=%q)", gotCfg.KeySource)
	}
	if gotCfg.KeySource != config.KeySourceFile {
		t.Fatalf("keySource = %q, want %q", gotCfg.KeySource, config.KeySourceFile)
	}
	if gotCfg.Port != port {
		t.Fatalf("port = %d, want %d", gotCfg.Port, port)
	}
	wantExe := resolveAppExecutable(appPath)
	if gotExe != wantExe {
		t.Fatalf("launched %q, want %q", gotExe, wantExe)
	}
	if strings.Contains(out.String()+errb.String(), testAPIKey) {
		t.Fatalf("launch output leaked the stored key")
	}
}

func TestDoctorUsesStoredKeyAndConfiguredAppPath(t *testing.T) {
	dir, getenv := newTestConfigDir(t)
	appPath := writeFakeAppBundle(t, dir, "Antigravity 2")
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	if err := config.SaveStoredConfig(dir, config.StoredConfig{Port: freePort(t), AppPath: appPath}); err != nil {
		t.Fatalf("save stored config: %v", err)
	}

	cfg, err := config.LoadEffective(getenv)
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if cfg.KeySource != config.KeySourceFile || cfg.DeepSeekAPIKey.Raw() != testAPIKey {
		t.Fatalf("stored key not loaded: source=%q", cfg.KeySource)
	}
	if cfg.AppPath != appPath {
		t.Fatalf("app path = %q, want %q", cfg.AppPath, appPath)
	}

	srv := newDeepSeekStub(t, testAPIKey, []string{"deepseek-flash", "deepseek-v4-pro"}, nil, "")
	cfg.DeepSeekBaseURL = srv.URL

	var out bytes.Buffer
	if err := RunDoctor(context.Background(), cfg, false, &out); err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{"[OK  ] deepseek_api", appPath, "deepseek-flash=true"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), testAPIKey) {
		t.Fatalf("doctor output leaked the stored key:\n%s", out.String())
	}
}

func TestDoctorWithoutKeyPrintsLoginHint(t *testing.T) {
	_, getenv := newTestConfigDir(t)
	var out, errb bytes.Buffer
	code := cmdDoctor([]string{"--port", strconv.Itoa(freePort(t))}, getenv, &out, &errb)
	if code == 0 {
		t.Fatalf("doctor must fail without an API key, stdout=%s", out.String())
	}
	for _, want := range []string{"deepseek_api", missingKeyHint()} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor report missing %q:\n%s", want, out.String())
		}
	}
	if !strings.Contains(errb.String(), "auth login") {
		t.Fatalf("doctor stderr missing login hint: %s", errb.String())
	}
}

func TestCLIOutputNeverLeaksAPIKey(t *testing.T) {
	dir := t.TempDir()
	if err := config.SaveStoredAPIKey(dir, config.NewSecretString(testAPIKey)); err != nil {
		t.Fatalf("save stored key: %v", err)
	}
	getenv := getenvMap(map[string]string{
		"DEEPSEEK_AGY_CONFIG_DIR": dir,
		"DEEPSEEK_API_KEY":        testAPIKey,
	})

	var combined strings.Builder
	record := func(out, errb *bytes.Buffer) {
		combined.WriteString(out.String())
		combined.WriteString(errb.String())
	}

	for _, args := range [][]string{
		{"version"},
		{"--help"},
		{"config", "show"},
		{"config", "show", "--json"},
		{"config", "path"},
		{"auth", "--help"},
		{"auth", "status", "--offline"},
		{"auth", "status", "--offline", "--json"},
	} {
		var out, errb bytes.Buffer
		if code := runCLIWithStdin(args, getenv, strings.NewReader(""), &out, &errb); code != 0 {
			t.Fatalf("%v exit=%d stderr=%s", args, code, errb.String())
		}
		record(&out, &errb)
	}

	// A key that the upstream echoes back in an error message must still be redacted.
	var out, errb bytes.Buffer
	code := cmdAuthWithDeps([]string{"status", "--json"}, authDeps{
		Getenv: getenv, Stdout: &out, Stderr: &errb,
		NewAPI: func(string, config.SecretString) authAPI {
			return failingAuthAPI{err: errors.New("upstream rejected " + testAPIKey)}
		},
	})
	if code == 0 {
		t.Fatalf("expected status to fail when the API rejects the key")
	}
	record(&out, &errb)

	if strings.Contains(combined.String(), testAPIKey) {
		t.Fatalf("a command leaked the raw API key:\n%s", combined.String())
	}
}

// Regression tests for the auditor's findings on #62.

func TestLaunchRestartDoesNotQuitWhenPreflightFails(t *testing.T) {
	t.Run("missing api key", func(t *testing.T) {
		cfg := config.Config{
			Host:            "127.0.0.1",
			Port:            freePort(t),
			DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
			ConfigDir:       t.TempDir(),
			IdleWatchdog:    config.DefaultIdleWatchdog,
		}
		var out bytes.Buffer
		err := RunLaunch(context.Background(), LaunchOptions{
			AppPath: "/Applications/Antigravity 2.app",
			Restart: true,
		}, cfg, LaunchDeps{
			IsRunning: func(string) (bool, error) { return true, nil },
			QuitApp: func(context.Context, string) error {
				t.Fatal("a running app must not be quit when pre-flight validation fails")
				return nil
			},
			StartApp: func(context.Context, string, []string) error {
				t.Fatal("StartApp must not run when validation fails")
				return nil
			},
			Stdout: &out,
		})
		if err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
			t.Fatalf("expected a missing-key error before any quit, got: %v", err)
		}
		if strings.Contains(out.String(), "graceful quit") {
			t.Fatalf("quit was attempted before validation:\n%s", out.String())
		}
	})

	t.Run("validation precedes the bundle check", func(t *testing.T) {
		// Hermetic ordering proof: the app bundle does not exist here, so if the filesystem
		// check ran first the error would be "executable not found" instead of the key error.
		cfg := config.Config{
			Host:            "127.0.0.1",
			Port:            freePort(t),
			DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
			ConfigDir:       t.TempDir(),
			IdleWatchdog:    config.DefaultIdleWatchdog,
		}
		err := RunLaunch(context.Background(), LaunchOptions{
			AppPath: filepath.Join(t.TempDir(), "Not Installed.app"),
			Restart: true,
		}, cfg, LaunchDeps{
			IsRunning: func(string) (bool, error) { return true, nil },
			QuitApp: func(context.Context, string) error {
				t.Fatal("QuitApp must not run for an invalid configuration")
				return nil
			},
			Stdout: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
			t.Fatalf("expected cfg.Validate to run before the app bundle stat, got: %v", err)
		}
		if strings.Contains(err.Error(), "executable not found") {
			t.Fatalf("bundle stat ran before config validation: %v", err)
		}
	})

	t.Run("invalid host", func(t *testing.T) {
		cfg := config.Config{
			Host:            "example.com",
			Port:            freePort(t),
			DeepSeekAPIKey:  config.NewSecretString("sk-preflight-secret"),
			DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
			ConfigDir:       t.TempDir(),
			IdleWatchdog:    config.DefaultIdleWatchdog,
		}
		err := RunLaunch(context.Background(), LaunchOptions{
			AppPath: "/Applications/Antigravity 2.app",
			Restart: true,
		}, cfg, LaunchDeps{
			IsRunning: func(string) (bool, error) { return true, nil },
			QuitApp: func(context.Context, string) error {
				t.Fatal("a running app must not be quit when --host is not loopback")
				return nil
			},
			StartApp: func(context.Context, string, []string) error {
				t.Fatal("StartApp must not run when --host is not loopback")
				return nil
			},
			Stdout: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("expected a loopback validation error before any quit, got: %v", err)
		}
	})
}

func TestLaunchRestartBoundsHangingQuitRequest(t *testing.T) {
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            freePort(t),
		DeepSeekAPIKey:  config.NewSecretString("sk-restart-secret"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}
	var out bytes.Buffer
	start := time.Now()
	err := RunLaunch(context.Background(), LaunchOptions{
		AppPath: "/Applications/Antigravity 2.app",
		Restart: true,
	}, cfg, LaunchDeps{
		IsRunning:      func(string) (bool, error) { return true, nil },
		AppExitTimeout: 150 * time.Millisecond,
		QuitApp: func(ctx context.Context, _ string) error {
			<-ctx.Done() // simulate osascript blocked behind an unsaved-work dialog
			return ctx.Err()
		},
		StartApp: func(context.Context, string, []string) error {
			t.Fatal("StartApp must not run after a quit timeout")
			return nil
		},
		Stdout: &out,
	})
	if err == nil || !strings.Contains(err.Error(), "did not exit") || !strings.Contains(err.Error(), appQuitShortcut) {
		t.Fatalf("expected the actionable quit-timeout error (%s), got: %v", appQuitShortcut, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("quit request was not bounded by AppExitTimeout: elapsed %s", elapsed)
	}
}

func TestLaunchRestartReportsQuitFailureWithoutLaunching(t *testing.T) {
	cfg := config.Config{
		Host:            "127.0.0.1",
		Port:            freePort(t),
		DeepSeekAPIKey:  config.NewSecretString("sk-restart-secret"),
		DeepSeekBaseURL: config.DefaultDeepSeekBaseURL,
		ConfigDir:       t.TempDir(),
		IdleWatchdog:    config.DefaultIdleWatchdog,
	}
	err := RunLaunch(context.Background(), LaunchOptions{
		AppPath: "/Applications/Antigravity 2.app",
		Restart: true,
	}, cfg, LaunchDeps{
		IsRunning: func(string) (bool, error) { return true, nil },
		QuitApp:   func(context.Context, string) error { return errors.New("osascript exploded") },
		StartApp: func(context.Context, string, []string) error {
			t.Fatal("StartApp must not run when the quit request failed")
			return nil
		},
		Stdout: io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "osascript exploded") {
		t.Fatalf("expected the quit failure to surface, got: %v", err)
	}
}

func TestEchoRestorerRestoresOnce(t *testing.T) {
	calls := 0
	echo := &echoRestorer{restore: func() { calls++ }}
	echo.Restore()
	echo.Restore()
	if calls != 1 {
		t.Fatalf("restore ran %d times, want exactly 1 (signal path and defer path must not both run stty echo)", calls)
	}
	var nilRestorer *echoRestorer
	nilRestorer.Restore() // must not panic
}

func TestServePassthroughOnlyFailureOmitsMissingKeyHint(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_, getenv := newTestConfigDir(t)

	var out, errb bytes.Buffer
	if code := cmdServe([]string{"--port", port, "--allow-passthrough-only"}, getenv, &out, &errb); code == 0 {
		t.Fatalf("expected serve to fail on an occupied port")
	}
	if !strings.Contains(errb.String(), "serve failed") {
		t.Fatalf("expected a listen failure, got: %s", errb.String())
	}
	if strings.Contains(errb.String(), "no DeepSeek API key found") {
		t.Fatalf("passthrough-only serve must not claim a key is missing:\n%s", errb.String())
	}

	// Without the passthrough escape hatch the same failure must keep the actionable hint.
	out.Reset()
	errb.Reset()
	if code := cmdServe([]string{"--port", port}, getenv, &out, &errb); code == 0 {
		t.Fatalf("expected serve to fail on an occupied port")
	}
	if !strings.Contains(errb.String(), "no DeepSeek API key found") {
		t.Fatalf("missing-key hint disappeared for a key-requiring serve:\n%s", errb.String())
	}
}
