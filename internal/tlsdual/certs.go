package tlsdual

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	caValidityDuration   = 10 * 365 * 24 * time.Hour
	leafValidityDuration = 825 * 24 * time.Hour
	renewalWindow        = 30 * 24 * time.Hour
)

var systemCABundleCandidates = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

// CertPaths holds the paths to generated local TLS materials and combined CA bundle.
type CertPaths struct {
	CertsDir   string
	CACert     string
	CAKey      string
	ServerCert string
	ServerKey  string
	CABundle   string
}

// EnsureLocalCerts creates or reuses an ECDSA P-256 local CA, a loopback leaf
// certificate (127.0.0.1, ::1, localhost), and a combined system+local CA bundle.
func EnsureLocalCerts(certsDir string) (CertPaths, *tls.Config, error) {
	dir := strings.TrimSpace(certsDir)
	if dir == "" {
		return CertPaths{}, nil, errors.New("certsDir cannot be empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return CertPaths{}, nil, fmt.Errorf("create certs dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return CertPaths{}, nil, fmt.Errorf("chmod certs dir: %w", err)
	}

	paths := CertPaths{
		CertsDir:   dir,
		CACert:     filepath.Join(dir, "ca.crt"),
		CAKey:      filepath.Join(dir, "ca.key"),
		ServerCert: filepath.Join(dir, "server.crt"),
		ServerKey:  filepath.Join(dir, "server.key"),
		CABundle:   filepath.Join(dir, "ca-bundle.pem"),
	}

	caCert, caKey, caPEM, err := loadOrCreateCA(paths.CACert, paths.CAKey)
	if err != nil {
		return CertPaths{}, nil, err
	}
	if err := ensureLeafCert(paths.ServerCert, paths.ServerKey, caCert, caKey); err != nil {
		return CertPaths{}, nil, err
	}

	var bundle bytes.Buffer
	if sysPEM := readSystemCABundle(paths.CABundle); len(sysPEM) > 0 {
		bundle.Write(sysPEM)
		if sysPEM[len(sysPEM)-1] != '\n' {
			bundle.WriteByte('\n')
		}
	}
	bundle.Write(caPEM)
	if err := writeFileAtomically(paths.CABundle, bundle.Bytes(), 0o644); err != nil {
		return CertPaths{}, nil, fmt.Errorf("write ca-bundle.pem: %w", err)
	}

	pair, err := tls.LoadX509KeyPair(paths.ServerCert, paths.ServerKey)
	if err != nil {
		return CertPaths{}, nil, fmt.Errorf("load server keypair: %w", err)
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{pair},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"h2", "http/1.1"},
	}
	return paths, tlsCfg, nil
}

func loadOrCreateCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	if cert, key, certPEM, err := loadValidCA(certPath, keyPath); err == nil {
		return cert, key, certPEM, nil
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate CA key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, nil, err
	}
	now := time.Now().Add(-5 * time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "deepseek-agy Local CA",
			Organization: []string{"deepseek-agy"},
		},
		NotBefore:             now,
		NotAfter:              now.Add(caValidityDuration),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create CA cert: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse CA cert: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal CA key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomically(keyPath, keyPEM, 0o600); err != nil {
		return nil, nil, nil, fmt.Errorf("write CA key: %w", err)
	}
	if err := writeFileAtomically(certPath, certPEM, 0o644); err != nil {
		return nil, nil, nil, fmt.Errorf("write CA cert: %w", err)
	}
	return cert, key, certPEM, nil
}

func loadValidCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) == 0 {
		return nil, nil, nil, errors.New("invalid CA keypair")
	}
	ecKey, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, nil, nil, errors.New("unexpected CA key algorithm")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, nil, err
	}
	if !cert.IsCA || time.Now().Add(renewalWindow).After(cert.NotAfter) {
		return nil, nil, nil, errors.New("CA expired or not a CA")
	}
	if err := ensurePermissions(keyPath, 0o600); err != nil {
		return nil, nil, nil, err
	}
	if err := ensurePermissions(certPath, 0o644); err != nil {
		return nil, nil, nil, err
	}
	return cert, ecKey, certPEM, nil
}

func ensureLeafCert(certPath, keyPath string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey) error {
	if leafValid(certPath, keyPath, caCert) {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate server key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return err
	}
	now := time.Now().Add(-5 * time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "127.0.0.1",
			Organization: []string{"deepseek-agy"},
		},
		NotBefore:   now,
		NotAfter:    now.Add(leafValidityDuration),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:    []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("sign server cert: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return fmt.Errorf("marshal server key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomically(keyPath, keyPEM, 0o600); err != nil {
		return fmt.Errorf("write server key: %w", err)
	}
	if err := writeFileAtomically(certPath, certPEM, 0o644); err != nil {
		return fmt.Errorf("write server cert: %w", err)
	}
	return nil
}

func leafValid(certPath, keyPath string, caCert *x509.Certificate) bool {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return false
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) == 0 {
		return false
	}
	ecKey, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return false
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || time.Now().Add(renewalWindow).After(cert.NotAfter) {
		return false
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
		if _, err := cert.Verify(x509.VerifyOptions{
			Roots:     roots,
			DNSName:   host,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			return false
		}
	}
	if err := ensurePermissions(keyPath, 0o600); err != nil {
		return false
	}
	if err := ensurePermissions(certPath, 0o644); err != nil {
		return false
	}
	return true
}

// ClientTLSConfigFromEnv returns a TLS client config that extends the system
// root pool with any PEM certificates referenced by SSL_CERT_FILE or
// CURL_CA_BUNDLE. On macOS, Go's native crypto/x509 verifier ignores
// SSL_CERT_FILE unless explicitly appended to RootCAs. Returns nil when no
// extra CA bundle is configured so callers keep Go's default OS verification.
func ClientTLSConfigFromEnv() *tls.Config {
	var extraPEMs [][]byte
	seen := make(map[string]struct{})
	for _, envKey := range []string{"SSL_CERT_FILE", "CURL_CA_BUNDLE"} {
		p := strings.TrimSpace(os.Getenv(envKey))
		if p == "" {
			continue
		}
		clean := normalizeCertPath(p)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		if raw, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			extraPEMs = append(extraPEMs, raw)
		}
	}
	if len(extraPEMs) == 0 {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	var added bool
	for _, pemBytes := range extraPEMs {
		if pool.AppendCertsFromPEM(pemBytes) {
			added = true
		}
	}
	if !added {
		return nil
	}
	return &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS12,
	}
}

func normalizeCertPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		return abs
	}
	return clean
}

func readSystemCABundle(excludePath string) []byte {
	cleanExclude := normalizeCertPath(excludePath)

	var out bytes.Buffer
	appendPEM := func(raw []byte) {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.Write(trimmed)
		out.WriteByte('\n')
	}

	var loadedSystem string
	for _, p := range systemCABundleCandidates {
		if p == "" {
			continue
		}
		cleanP := normalizeCertPath(p)
		if cleanP == cleanExclude {
			continue
		}
		if raw, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			appendPEM(raw)
			loadedSystem = cleanP
			break
		}
	}

	if envPath := strings.TrimSpace(os.Getenv("SSL_CERT_FILE")); envPath != "" {
		cleanEnv := normalizeCertPath(envPath)
		if cleanEnv != cleanExclude && cleanEnv != loadedSystem {
			if raw, err := os.ReadFile(envPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
				appendPEM(raw)
			}
		}
	}
	return out.Bytes()
}

func randomSerial() (*big.Int, error) {
	max := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, new(big.Int).Sub(max, big.NewInt(1)))
	if err != nil {
		return nil, fmt.Errorf("generate serial number: %w", err)
	}
	return n.Add(n, big.NewInt(1)), nil
}

func ensurePermissions(path string, mode os.FileMode) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != mode {
		return os.Chmod(path, mode)
	}
	return nil
}

func writeFileAtomically(path string, data []byte, mode os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return ensurePermissions(path, mode)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cert-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
