package server_test

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/server"
)

func TestBrowserGuardAllowsNonBrowserHostAndRejectsOriginNullDNSRebind(t *testing.T) {
	okHandler := server.BrowserGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	tests := []struct {
		name         string
		host         string
		origin       string
		secFetchSite string
		useTLS       bool
		wantCode     int
	}{
		{
			name:     "non-browser TLS SNI host without Origin or Sec-Fetch-Site allowed",
			host:     "daily-cloudcode-pa.googleapis.com:443",
			wantCode: http.StatusOK,
		},
		{
			name:     "same-origin 127.0.0.1 HTTP allowed",
			host:     "127.0.0.1:24181",
			origin:   "http://127.0.0.1:24181",
			wantCode: http.StatusOK,
		},
		{
			name:         "same-origin localhost with Sec-Fetch-Site same-origin allowed",
			host:         "localhost:24181",
			origin:       "http://localhost:24181",
			secFetchSite: "same-origin",
			wantCode:     http.StatusOK,
		},
		{
			name:     "same-origin IPv6 loopback over TLS allowed",
			host:     "[::1]:24181",
			origin:   "https://[::1]:24181",
			useTLS:   true,
			wantCode: http.StatusOK,
		},
		{
			name:     "https same-origin over plain HTTP rejected",
			host:     "127.0.0.1:24181",
			origin:   "https://127.0.0.1:24181",
			useTLS:   false,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "vscode-file origin allowed on loopback host",
			host:     "127.0.0.1:24181",
			origin:   "vscode-file://vscode-app",
			wantCode: http.StatusOK,
		},
		{
			name:         "vscode-webview origin allowed even with cross-site Sec-Fetch-Site",
			host:         "127.0.0.1:24181",
			origin:       "vscode-webview://0a1b2c3d",
			secFetchSite: "cross-site",
			wantCode:     http.StatusOK,
		},
		{
			name:     "Origin null rejected as 403",
			host:     "127.0.0.1:24181",
			origin:   "null",
			wantCode: http.StatusForbidden,
		},
		{
			name:     "external Origin rejected as 403",
			host:     "127.0.0.1:24181",
			origin:   "https://evil.example",
			wantCode: http.StatusForbidden,
		},
		{
			name:     "different loopback port cross-origin rejected as 403",
			host:     "127.0.0.1:24181",
			origin:   "http://127.0.0.1:3000",
			wantCode: http.StatusForbidden,
		},
		{
			name:     "DNS rebinding non-loopback Host with matching Origin rejected as 403",
			host:     "rebind.attacker.example:24181",
			origin:   "http://rebind.attacker.example:24181",
			wantCode: http.StatusForbidden,
		},
		{
			name:         "Sec-Fetch-Site cross-site without Origin rejected as 403",
			host:         "127.0.0.1:24181",
			secFetchSite: "cross-site",
			wantCode:     http.StatusForbidden,
		},
		{
			name:         "Sec-Fetch-Site same-site without Origin rejected as 403",
			host:         "127.0.0.1:24181",
			secFetchSite: "same-site",
			wantCode:     http.StatusForbidden,
		},
		{
			name:     "file origin scheme rejected as 403",
			host:     "127.0.0.1:24181",
			origin:   "file:///Users/victim/index.html",
			wantCode: http.StatusForbidden,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:generateContent", strings.NewReader(`{}`))
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			if tc.useTLS {
				req.TLS = &tls.ConnectionState{}
			}
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantCode == http.StatusForbidden {
				var errEnv gemini.APIError
				if err := json.Unmarshal(rec.Body.Bytes(), &errEnv); err != nil {
					t.Fatalf("expected Gemini JSON error body, got %q: %v", rec.Body.String(), err)
				}
				if errEnv.Error.Code != http.StatusForbidden || errEnv.Error.Status != "PERMISSION_DENIED" {
					t.Fatalf("unexpected error envelope: %+v", errEnv)
				}
				if tc.origin != "" && tc.origin != "null" && strings.Contains(errEnv.Error.Message, tc.origin) {
					t.Fatalf("error message echoed untrusted Origin: %q", errEnv.Error.Message)
				}
			}
		})
	}
}
