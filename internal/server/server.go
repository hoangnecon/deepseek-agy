package server

import (
	"crypto/tls"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/catalog"
	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/passthrough"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

// Server wires the Deepseekagy loopback gateway routes, translator, catalog
// injection, and byte-for-byte CloudCode/AICode/Gemini/gRPC passthrough.
type Server struct {
	cfg      config.Config
	certs    tlsdual.CertPaths
	dsClient *deepseek.Client
	cache    *replay.Cache
	proxy    *passthrough.Proxy
	mux      *http.ServeMux
}

// New constructs a Server with normalized defaults for optional collaborators.
func New(
	cfg config.Config,
	certs tlsdual.CertPaths,
	dsClient *deepseek.Client,
	cache *replay.Cache,
	proxy *passthrough.Proxy,
) *Server {
	if len(cfg.CloudCodeURLs) == 0 {
		cfg.CloudCodeURLs = config.DefaultCloudCodeURLs()
	} else {
		cfg.CloudCodeURLs = slices.Clone(cfg.CloudCodeURLs)
	}
	if strings.TrimSpace(cfg.GeminiBaseURL) == "" {
		cfg.GeminiBaseURL = config.DefaultGeminiBaseURL
	}
	if strings.TrimSpace(cfg.AICodeBaseURL) == "" {
		cfg.AICodeBaseURL = config.DefaultAICodeBaseURL
	}
	if cache == nil {
		cache = replay.NewCache(0, 0, 0)
	}
	if proxy == nil {
		proxy = passthrough.NewProxy(nil)
	}

	s := &Server{
		cfg:      cfg,
		certs:    certs,
		dsClient: dsClient,
		cache:    cache,
		proxy:    proxy,
		mux:      http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the root HTTP handler protected by BrowserGuard.
func (s *Server) Handler() http.Handler {
	return BrowserGuard(s.mux)
}

// NewHTTPServer builds an *http.Server configured for dual HTTP+TLS (h2) serving
// with WriteTimeout disabled for long SSE and bidirectional gRPC streams.
func (s *Server) NewHTTPServer(tlsCfg *tls.Config) *http.Server {
	return &http.Server{
		Addr:              s.cfg.ListenAddr(),
		Handler:           s.Handler(),
		TLSConfig:         tlsCfg,
		WriteTimeout:      0,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/", s.dispatch)
}

func (s *Server) catalogOpts() catalog.Options {
	return catalog.Options{
		EnablePro:   s.cfg.EnablePro,
		DisableFast: s.cfg.NoFast,
	}
}
