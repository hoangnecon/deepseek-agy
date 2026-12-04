//go:build windows

package tlsdual

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"syscall"
	"time"
	"unsafe"
)

// loadPlatformSystemCAs exports non-expired root CA certificates from the
// Windows system ROOT certificate store via crypt32.dll (through Go's stdlib
// syscall bindings for CertOpenSystemStoreW, CertEnumCertificatesInStore, and
// CertCloseStore).
func loadPlatformSystemCAs(_ string) ([]byte, string) {
	return exportWindowsRootCAs(time.Now()), ""
}

func exportWindowsRootCAs(now time.Time) []byte {
	storeName, err := syscall.UTF16PtrFromString("ROOT")
	if err != nil {
		return nil
	}
	store, err := syscall.CertOpenSystemStore(0, storeName)
	if err != nil || store == 0 {
		return nil
	}
	defer func() {
		_ = syscall.CertCloseStore(store, 0)
	}()

	var ders [][]byte
	seen := make(map[string]struct{})
	var cur *syscall.CertContext
	defer func() {
		if cur != nil {
			_ = syscall.CertFreeCertificateContext(cur)
		}
	}()

	for {
		next, err := syscall.CertEnumCertificatesInStore(store, cur)
		// CertEnumCertificatesInStore always frees the previous non-nil context,
		// even when enumeration finishes or returns an error.
		cur = next
		if err != nil || cur == nil {
			break
		}
		if cur.EncodingType&syscall.X509_ASN_ENCODING == 0 {
			continue
		}
		if cur.EncodedCert == nil || cur.Length == 0 {
			continue
		}
		der := bytes.Clone(unsafe.Slice(cur.EncodedCert, cur.Length))
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		if now.After(cert.NotAfter) {
			continue
		}
		key := string(cert.Raw)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		ders = append(ders, cert.Raw)
	}

	if len(ders) == 0 {
		return nil
	}
	slices.SortFunc(ders, bytes.Compare)

	var out bytes.Buffer
	for _, der := range ders {
		_ = pem.Encode(&out, &pem.Block{
			Type:  "CERTIFICATE",
			Bytes: der,
		})
	}
	return out.Bytes()
}
