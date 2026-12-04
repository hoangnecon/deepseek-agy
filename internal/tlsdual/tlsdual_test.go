package tlsdual_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func writeFakeSystemCA(t *testing.T, path string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate fake sys CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(9001),
		Subject:               pkix.Name{CommonName: "Fake System Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create fake sys CA cert: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(path, pemBytes, 0o644); err != nil {
		t.Fatalf("write fake sys CA: %v", err)
	}
	return pemBytes
}

func parseSinglePEMCert(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cert %s: %v", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatalf("expected CERTIFICATE PEM in %s", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert %s: %v", path, err)
	}
	return cert
}

func TestEnsureLocalCertsPermissionsSANsAndReuse(t *testing.T) {
	tmp := t.TempDir()
	sysCAPath := filepath.Join(tmp, "sys-ca.pem")
	sysCAPEM := writeFakeSystemCA(t, sysCAPath)
	t.Setenv("SSL_CERT_FILE", sysCAPath)

	certsDir := filepath.Join(tmp, "certs")
	paths, tlsCfg, err := tlsdual.EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	dirInfo, err := os.Stat(paths.CertsDir)
	if err != nil {
		t.Fatalf("stat certs dir: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("certs dir perm = %04o, want 0700", perm)
		}
	}

	for _, keyPath := range []string{paths.CAKey, paths.ServerKey} {
		info, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat key %s: %v", keyPath, err)
		}
		if runtime.GOOS != "windows" {
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("key %s perm = %04o, want 0600", keyPath, perm)
			}
		}
	}

	for _, pubPath := range []string{paths.CACert, paths.ServerCert, paths.CABundle} {
		info, err := os.Stat(pubPath)
		if err != nil {
			t.Fatalf("stat pub %s: %v", pubPath, err)
		}
		if runtime.GOOS != "windows" {
			if perm := info.Mode().Perm(); perm != 0o644 {
				t.Fatalf("pub %s perm = %04o, want 0644", pubPath, perm)
			}
		}
	}

	caCert := parseSinglePEMCert(t, paths.CACert)
	if !caCert.IsCA {
		t.Fatalf("expected ca.crt IsCA=true")
	}
	caPub, ok := caCert.PublicKey.(*ecdsa.PublicKey)
	if !ok || caPub.Curve != elliptic.P256() {
		t.Fatalf("expected ECDSA P-256 CA public key, got %T", caCert.PublicKey)
	}

	leafCert := parseSinglePEMCert(t, paths.ServerCert)
	leafPub, ok := leafCert.PublicKey.(*ecdsa.PublicKey)
	if !ok || leafPub.Curve != elliptic.P256() {
		t.Fatalf("expected ECDSA P-256 leaf public key, got %T", leafCert.PublicKey)
	}

	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
		if _, err := leafCert.Verify(x509.VerifyOptions{
			Roots:     roots,
			DNSName:   host,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Fatalf("leaf verify for %q failed: %v", host, err)
		}
	}

	bundleBytes, err := os.ReadFile(paths.CABundle)
	if err != nil {
		t.Fatalf("read ca-bundle.pem: %v", err)
	}
	caPEMBytes, err := os.ReadFile(paths.CACert)
	if err != nil {
		t.Fatalf("read ca.crt: %v", err)
	}
	if !bytes.Contains(bundleBytes, bytes.TrimSpace(sysCAPEM)) {
		t.Fatalf("ca-bundle.pem missing system CA")
	}
	if !bytes.Contains(bundleBytes, bytes.TrimSpace(caPEMBytes)) {
		t.Fatalf("ca-bundle.pem missing local CA")
	}

	if tlsCfg == nil || tlsCfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected tlsCfg with MinVersion TLS 1.2, got %+v", tlsCfg)
	}
	if !slices.Contains(tlsCfg.NextProtos, "h2") || !slices.Contains(tlsCfg.NextProtos, "http/1.1") {
		t.Fatalf("expected NextProtos to contain h2 and http/1.1, got %v", tlsCfg.NextProtos)
	}

	// Second call (even with SSL_CERT_FILE pointing at ca-bundle.pem itself) must reuse existing certs cleanly.
	t.Setenv("SSL_CERT_FILE", paths.CABundle)
	paths2, _, err := tlsdual.EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("second EnsureLocalCerts: %v", err)
	}
	caCert2 := parseSinglePEMCert(t, paths2.CACert)
	leafCert2 := parseSinglePEMCert(t, paths2.ServerCert)
	if caCert.SerialNumber.Cmp(caCert2.SerialNumber) != 0 {
		t.Fatalf("CA serial changed on reuse: %v != %v", caCert.SerialNumber, caCert2.SerialNumber)
	}
	if leafCert.SerialNumber.Cmp(leafCert2.SerialNumber) != 0 {
		t.Fatalf("leaf serial changed on reuse: %v != %v", leafCert.SerialNumber, leafCert2.SerialNumber)
	}
	bundleBytes2, err := os.ReadFile(paths2.CABundle)
	if err != nil {
		t.Fatalf("read ca-bundle.pem second time: %v", err)
	}
	if gotCount := bytes.Count(bundleBytes2, bytes.TrimSpace(caPEMBytes)); gotCount != 1 {
		t.Fatalf("expected local CA once in ca-bundle.pem, found %d times", gotCount)
	}
}

func startTestDualServer(t *testing.T) (string, tlsdual.CertPaths) {
	t.Helper()
	tmp := t.TempDir()
	sysCAPath := filepath.Join(tmp, "sys-ca.pem")
	writeFakeSystemCA(t, sysCAPath)
	t.Setenv("SSL_CERT_FILE", sysCAPath)

	paths, tlsCfg, err := tlsdual.EnsureLocalCerts(filepath.Join(tmp, "certs"))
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
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"service":"deepseek-agy"}`))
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
	return rawLn.Addr().String(), paths
}

func newH2ClientFromBundle(t *testing.T, bundlePath string) *http.Client {
	t.Helper()
	pemData, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("read bundle: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		t.Fatalf("failed to parse certs from %s", bundlePath)
	}
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				NextProtos: []string{"h2"},
			},
		},
	}
}

func TestWrapDualListenerServesHTTPAndHTTPSH2OnSamePort(t *testing.T) {
	addr, paths := startTestDualServer(t)

	// Plain HTTP on the port
	plainClient := &http.Client{Timeout: 2 * time.Second}
	respPlain, err := plainClient.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("plain HTTP GET failed: %v", err)
	}
	bodyPlain, _ := io.ReadAll(respPlain.Body)
	respPlain.Body.Close()
	if respPlain.StatusCode != http.StatusOK || !bytes.Contains(bodyPlain, []byte(`"deepseek-agy"`)) {
		t.Fatalf("unexpected plain response: status=%d body=%s", respPlain.StatusCode, bodyPlain)
	}

	// HTTPS HTTP/2 on the exact same port verified with ca-bundle.pem
	h2Client := newH2ClientFromBundle(t, paths.CABundle)
	respTLS, err := h2Client.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("TLS h2 GET failed: %v", err)
	}
	bodyTLS, _ := io.ReadAll(respTLS.Body)
	respTLS.Body.Close()
	if respTLS.StatusCode != http.StatusOK || respTLS.ProtoMajor != 2 {
		t.Fatalf("expected 200 HTTP/2, got status=%d proto=%s body=%s", respTLS.StatusCode, respTLS.Proto, bodyTLS)
	}
}

func TestWrapDualListenerSilentClientDoesNotStallAccept(t *testing.T) {
	addr, paths := startTestDualServer(t)

	// Open a silent TCP socket that sends 0 bytes and stays open.
	silentConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial silent conn: %v", err)
	}
	defer silentConn.Close()

	// Subsequent plain HTTP and TLS requests must complete well below the 5s peek deadline.
	start := time.Now()
	plainClient := &http.Client{Timeout: 1500 * time.Millisecond}
	respPlain, err := plainClient.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("plain HTTP stalled behind silent client: %v", err)
	}
	respPlain.Body.Close()

	h2Client := newH2ClientFromBundle(t, paths.CABundle)
	h2Client.Timeout = 1500 * time.Millisecond
	respTLS, err := h2Client.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("TLS h2 stalled behind silent client: %v", err)
	}
	respTLS.Body.Close()

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("requests took too long (%v); silent client stalled Accept()", elapsed)
	}
}

func TestClientTLSConfigFromEnvTrustsCustomCAAndReturnsNilWhenUnset(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("CURL_CA_BUNDLE", "")
	if cfg := tlsdual.ClientTLSConfigFromEnv(); cfg != nil {
		t.Fatalf("expected nil tls.Config when no env CA set, got %+v", cfg)
	}

	addr, paths := startTestDualServer(t)
	t.Setenv("SSL_CERT_FILE", paths.CACert)
	cfg := tlsdual.ClientTLSConfigFromEnv()
	if cfg == nil || cfg.RootCAs == nil {
		t.Fatalf("expected non-nil RootCAs when SSL_CERT_FILE is set")
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: cfg,
		},
	}
	resp, err := client.Get("https://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("HTTPS GET using ClientTLSConfigFromEnv failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}
