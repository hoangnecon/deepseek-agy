package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
)

// DoctorCheck records one pre-flight diagnostic result.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "fail"
	Detail string `json:"detail"`
}

// DoctorReport aggregates all pre-flight diagnostics for CLI or JSON output.
type DoctorReport struct {
	OK         bool          `json:"ok"`
	GatewayURL string        `json:"gatewayUrl"`
	Checks     []DoctorCheck `json:"checks"`
}

// RunDoctor inspects runtime/app bundle presence, local CA/server certs, gateway /healthz
// identity, and live DeepSeek /models connectivity.
func RunDoctor(ctx context.Context, cfg config.Config, jsonOut bool, stdout io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	baseURL := "http://" + cfg.ListenAddr()
	report := DoctorReport{
		OK:         true,
		GatewayURL: baseURL,
	}

	// 1. Go runtime + Antigravity Desktop presence. The app path comes from the effective
	// configuration (flag > env > config.json > default), so a non-standard install is checked
	// where the user actually pointed it.
	appPath := cfg.AppPath
	if strings.TrimSpace(appPath) == "" {
		appPath = defaultAntigravityAppPath()
	}
	appExe := resolveAppExecutable(appPath)
	if _, err := os.Stat(appExe); err == nil {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "runtime_and_app",
			Status: "ok",
			Detail: fmt.Sprintf("%s; found %s", runtime.Version(), appExe),
		})
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "runtime_and_app",
			Status: "warn",
			Detail: fmt.Sprintf("%s; %s not found (%v)", runtime.Version(), appExe, err),
		})
	}

	// 2. Local CA/server cert bundle validity.
	certsDir := cfg.CertsDir()
	caBundlePath := filepath.Join(certsDir, "ca-bundle.pem")
	certStatus, certDetail := checkLocalCerts(certsDir)
	report.Checks = append(report.Checks, DoctorCheck{
		Name:   "local_certs",
		Status: certStatus,
		Detail: certDetail,
	})
	if certStatus == "fail" {
		report.OK = false
	}

	// 3. Gateway /healthz identity check.
	expectedCA := ""
	if certStatus == "ok" {
		expectedCA = caBundlePath
	}
	up, hErr := CheckHealthz(ctx, &http.Client{Timeout: 2 * time.Second}, baseURL, expectedCA)
	switch {
	case hErr != nil:
		report.OK = false
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "gateway_healthz",
			Status: "fail",
			Detail: config.RedactSecrets(hErr.Error(), cfg.DeepSeekAPIKey),
		})
	case up:
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "gateway_healthz",
			Status: "ok",
			Detail: fmt.Sprintf("%s/healthz verified (service=deepseek-agy)", baseURL),
		})
	default:
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "gateway_healthz",
			Status: "warn",
			Detail: fmt.Sprintf("not currently listening at %s (start with deepseek-agy serve or launch)", baseURL),
		})
	}

	// 4. DEEPSEEK_API_KEY + GET /models check.
	if cfg.DeepSeekAPIKey.IsEmpty() {
		report.OK = false
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "deepseek_api",
			Status: "fail",
			Detail: missingKeyHint(),
		})
	} else {
		dsClient := deepseek.NewClient(cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
		models, err := dsClient.ListModels(ctx)
		if err != nil {
			report.OK = false
			report.Checks = append(report.Checks, DoctorCheck{
				Name:   "deepseek_api",
				Status: "fail",
				Detail: config.RedactSecrets(err.Error(), cfg.DeepSeekAPIKey),
			})
		} else {
			var hasFlash, hasPro bool
			for _, m := range models.Data {
				if m.ID == deepseek.ModelFlash {
					hasFlash = true
				}
				if m.ID == deepseek.ModelV4Pro {
					hasPro = true
				}
			}
			if !hasFlash {
				report.OK = false
				report.Checks = append(report.Checks, DoctorCheck{
					Name:   "deepseek_api",
					Status: "fail",
					Detail: fmt.Sprintf("GET /models succeeded (%d models) but %q missing", len(models.Data), deepseek.ModelFlash),
				})
			} else {
				report.Checks = append(report.Checks, DoctorCheck{
					Name:   "deepseek_api",
					Status: "ok",
					Detail: fmt.Sprintf("GET /models verified: deepseek-flash=true, deepseek-v4-pro=%v (%d total)", hasPro, len(models.Data)),
				})
			}
		}
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		for _, chk := range report.Checks {
			fmt.Fprintf(stdout, "[%-4s] %-16s %s\n", strings.ToUpper(chk.Status), chk.Name, chk.Detail)
		}
	}

	if !report.OK {
		return errors.New("one or more doctor checks failed")
	}
	return nil
}

func checkLocalCerts(certsDir string) (status, detail string) {
	if _, err := os.Stat(certsDir); errors.Is(err, os.ErrNotExist) {
		return "warn", fmt.Sprintf("%s not initialized yet (created on serve/launch)", certsDir)
	}
	required := []struct {
		name string
		key  bool
	}{
		{"ca.crt", false},
		{"ca.key", true},
		{"server.crt", false},
		{"server.key", true},
		{"ca-bundle.pem", false},
	}
	for _, f := range required {
		p := filepath.Join(certsDir, f.name)
		info, err := os.Stat(p)
		if err != nil {
			return "fail", fmt.Sprintf("missing %s: %v", p, err)
		}
		if runtime.GOOS != "windows" && f.key && info.Mode().Perm()&0o077 != 0 {
			return "fail", fmt.Sprintf("insecure key permissions %04o on %s (want 0600)", info.Mode().Perm(), p)
		}
	}
	serverPEM, err := os.ReadFile(filepath.Join(certsDir, "server.crt"))
	if err != nil {
		return "fail", fmt.Sprintf("read server.crt: %v", err)
	}
	block, _ := pem.Decode(serverPEM)
	if block == nil {
		return "fail", "invalid PEM in server.crt"
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "fail", fmt.Sprintf("parse server.crt: %v", err)
	}
	if time.Now().After(cert.NotAfter) {
		return "fail", fmt.Sprintf("server.crt expired at %s", cert.NotAfter.Format(time.RFC3339))
	}
	return "ok", fmt.Sprintf("valid certs in %s (expires %s)", certsDir, cert.NotAfter.Format("2006-01-02"))
}
