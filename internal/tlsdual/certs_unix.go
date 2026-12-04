//go:build !windows

package tlsdual

import (
	"bytes"
	"os"
)

var systemCABundleCandidates = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

func loadPlatformSystemCAs(cleanExclude string) ([]byte, string) {
	for _, p := range systemCABundleCandidates {
		if p == "" {
			continue
		}
		cleanP := normalizeCertPath(p)
		if cleanP == cleanExclude {
			continue
		}
		if raw, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			return raw, cleanP
		}
	}
	return nil, ""
}
