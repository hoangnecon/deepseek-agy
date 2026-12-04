//go:build windows

package tlsdual_test

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func TestWindowsEnsureLocalCertsExportsSystemRootsAndLocalCA(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("CURL_CA_BUNDLE", "")

	beforeCall := time.Now()
	certsDir := filepath.Join(t.TempDir(), "certs")
	paths, _, err := tlsdual.EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	bundleBytes, err := os.ReadFile(paths.CABundle)
	if err != nil {
		t.Fatalf("read ca-bundle.pem: %v", err)
	}
	localCA := parseSinglePEMCert(t, paths.CACert)

	seen := make(map[string]struct{})
	var systemRootCount int
	var localCACount int

	rest := bundleBytes
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			if len(bytes.TrimSpace(rest)) != 0 {
				t.Fatalf("unexpected non-PEM trailing data in ca-bundle.pem")
			}
			break
		}
		if block.Type != "CERTIFICATE" {
			t.Fatalf("unexpected PEM block type %q in ca-bundle.pem", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("unparseable certificate in ca-bundle.pem: %v", err)
		}
		if beforeCall.After(cert.NotAfter) {
			t.Fatalf("expired certificate %q (NotAfter=%v) should not be exported", cert.Subject.CommonName, cert.NotAfter)
		}
		key := string(cert.Raw)
		if _, dup := seen[key]; dup {
			t.Fatalf("duplicate certificate %q in ca-bundle.pem", cert.Subject.CommonName)
		}
		seen[key] = struct{}{}

		if bytes.Equal(cert.Raw, localCA.Raw) {
			localCACount++
		} else {
			systemRootCount++
		}
	}

	if localCACount != 1 {
		t.Fatalf("expected local CA once in ca-bundle.pem, found %d", localCACount)
	}
	if systemRootCount == 0 {
		t.Fatalf("expected Windows ROOT store certificates in ca-bundle.pem, found 0")
	}

	// Verify the combined bundle validates the generated loopback leaf cert.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(bundleBytes) {
		t.Fatalf("failed to load ca-bundle.pem into CertPool")
	}
	leafCert := parseSinglePEMCert(t, paths.ServerCert)
	for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
		if _, err := leafCert.Verify(x509.VerifyOptions{
			Roots:     pool,
			DNSName:   host,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Fatalf("leaf verify against combined bundle for %q failed: %v", host, err)
		}
	}

	// Re-running with SSL_CERT_FILE set to ca-bundle.pem in altered casing must
	// exclude self case-insensitively and produce an identical bundle.
	altCase := strings.ToUpper(paths.CABundle)
	if altCase == paths.CABundle {
		altCase = strings.ToLower(paths.CABundle)
	}
	t.Setenv("SSL_CERT_FILE", altCase)
	paths2, _, err := tlsdual.EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("second EnsureLocalCerts with alt-case SSL_CERT_FILE: %v", err)
	}
	bundleBytes2, err := os.ReadFile(paths2.CABundle)
	if err != nil {
		t.Fatalf("read second ca-bundle.pem: %v", err)
	}
	if !bytes.Equal(bundleBytes, bundleBytes2) {
		t.Fatalf("ca-bundle.pem changed when SSL_CERT_FILE pointed to itself with different casing")
	}
}

func TestWindowsClientTLSConfigFromEnvWithCombinedBundle(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("CURL_CA_BUNDLE", "")

	if cfg := tlsdual.ClientTLSConfigFromEnv(); cfg != nil {
		t.Fatalf("expected nil tls.Config when env vars unset, got %+v", cfg)
	}

	paths, tlsCfg, err := tlsdual.EnsureLocalCerts(filepath.Join(t.TempDir(), "certs"))
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dualLn := tlsdual.WrapDualListener(rawLn, tlsCfg)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{
		Handler:           mux,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(dualLn)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
	})

	t.Setenv("SSL_CERT_FILE", paths.CABundle)
	t.Setenv("CURL_CA_BUNDLE", strings.ToUpper(paths.CABundle))

	clientCfg := tlsdual.ClientTLSConfigFromEnv()
	if clientCfg == nil || clientCfg.RootCAs == nil {
		t.Fatalf("expected non-nil client TLS config with RootCAs")
	}
	if clientCfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected MinVersion TLS 1.2, got %#x", clientCfg.MinVersion)
	}

	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig:   clientCfg,
		},
	}
	resp, err := client.Get("https://" + rawLn.Addr().String() + "/healthz")
	if err != nil {
		t.Fatalf("HTTPS GET with Windows ClientTLSConfigFromEnv failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}
