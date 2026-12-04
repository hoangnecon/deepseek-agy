package server

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
)

// BrowserGuard blocks browser-originated CSRF and DNS-rebinding requests while
// allowing non-browser clients (Electron/IDE/CLI/gRPC without Origin or
// Sec-Fetch-Site) and explicitly allowed same-origin or VS Code webview origins.
func BrowserGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, reason := browserRequestAllowed(r); !ok {
			gemini.WriteError(w, http.StatusForbidden, "PERMISSION_DENIED", reason)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func browserRequestAllowed(r *http.Request) (bool, string) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	secFetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
	if origin == "" && secFetchSite == "" {
		// Non-browser IDE/gRPC/CLI clients send neither header and may use
		// upstream Host values (e.g. daily-cloudcode-pa.googleapis.com:443) over TLS.
		return true, ""
	}
	if !isLoopbackHostPort(r.Host) {
		return false, "non-loopback Host for browser request blocked"
	}

	sameOrigin := isSameOrigin(origin, r)
	isWebview := isVSCodeWebviewOrigin(origin)

	if secFetchSite != "" && !strings.EqualFold(secFetchSite, "same-origin") && !isWebview {
		return false, "cross-site browser request blocked"
	}
	if origin == "" || sameOrigin || isWebview {
		return true, ""
	}
	if strings.EqualFold(origin, "null") {
		return false, "null-origin browser request blocked"
	}
	return false, "cross-origin browser request blocked"
}

func isLoopbackHostPort(hostPort string) bool {
	trimmed := strings.TrimSpace(hostPort)
	if trimmed == "" {
		return false
	}
	if host, port, err := net.SplitHostPort(trimmed); err == nil {
		p, perr := strconv.Atoi(port)
		if perr != nil || p < 1 || p > 65535 {
			return false
		}
		return config.IsLoopbackHost(host)
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	return config.IsLoopbackHost(trimmed)
}

func isSameOrigin(origin string, r *http.Request) bool {
	if origin == "" || r.Host == "" {
		return false
	}
	if strings.EqualFold(origin, "http://"+r.Host) {
		return true
	}
	return r.TLS != nil && strings.EqualFold(origin, "https://"+r.Host)
}

func isVSCodeWebviewOrigin(origin string) bool {
	if origin == "" || strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "vscode-file" || scheme == "vscode-webview"
}
