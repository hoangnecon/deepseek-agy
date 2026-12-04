package passthrough_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/passthrough"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestProxyDirectSHA256ByteIdentityPreservesGzipAndNativeBlobs(t *testing.T) {
	rawReq := []byte("  { \"contents\" : [ { \"parts\": [ { \"thoughtSignature\": \"native\\u002Bsig\" } ] } ] }\n")
	wantReqHash := sha256Hex(rawReq)

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	gz.Header.Comment = "native-proxy-byte-identity"
	_, _ = gz.Write([]byte(`{"native":  "compressed\njson", "whitespace":   true}`))
	_ = gz.Close()
	rawGzipResp := gzBuf.Bytes()
	wantGzipHash := sha256Hex(rawGzipResp)

	rawPlainResp := []byte("{\n  \"candidates\": [ { \"thoughtSignature\" : \"raw_sig_bytes\" } ]\n}")
	wantPlainHash := sha256Hex(rawPlainResp)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1alpha:gzip":
			body, _ := io.ReadAll(r.Body)
			if sha256Hex(body) != wantReqHash {
				t.Errorf("request body SHA-256 mismatch: got %s want %s", sha256Hex(body), wantReqHash)
			}
			if got := r.Header.Get("Accept-Encoding"); got != "br, gzip" {
				t.Errorf("Accept-Encoding = %q, want %q", got, "br, gzip")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("X-Upstream-Custom", "preserved")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawGzipResp)
		case "/v1alpha:plain":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawPlainResp)
		case "/v1alpha:redirect":
			w.Header().Set("Location", "https://example.com/target")
			w.WriteHeader(http.StatusFound)
			_, _ = w.Write([]byte("redirect-body"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	// Verify NewDefaultTransport explicitly disables compression and attempts HTTP/2.
	tr := passthrough.NewDefaultTransport()
	if !tr.DisableCompression || !tr.ForceAttemptHTTP2 {
		t.Fatalf("NewDefaultTransport must set DisableCompression=true and ForceAttemptHTTP2=true, got %+v", tr)
	}

	proxy := passthrough.NewProxy(nil)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyDirect(w, r, upstream.URL)
	}))
	defer gw.Close()

	// Client with DisableCompression: true so we observe exact wire bytes received from gateway.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DisableCompression: true},
	}

	// 1. Gzipped native response preserved byte-for-byte.
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1alpha:gzip?foo=1", bytes.NewReader(rawReq))
	req.Header.Set("Accept-Encoding", "br, gzip")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("gzip request: %v", err)
	}
	gotBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", resp.Header.Get("Content-Encoding"))
	}
	if resp.Header.Get("X-Upstream-Custom") != "preserved" {
		t.Fatalf("X-Upstream-Custom lost: %q", resp.Header.Get("X-Upstream-Custom"))
	}
	if sha256Hex(gotBody) != wantGzipHash {
		t.Fatalf("gzipped response SHA-256 mismatch: got %s want %s", sha256Hex(gotBody), wantGzipHash)
	}

	// 2. Uncompressed native response preserved byte-for-byte.
	resp2, err := client.Post(gw.URL+"/v1alpha:plain", "application/json", bytes.NewReader(rawReq))
	if err != nil {
		t.Fatalf("plain request: %v", err)
	}
	gotPlain, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if sha256Hex(gotPlain) != wantPlainHash {
		t.Fatalf("plain response SHA-256 mismatch: got %s want %s", sha256Hex(gotPlain), wantPlainHash)
	}

	// 3. 3xx redirect returned verbatim without following.
	resp3, err := client.Get(gw.URL + "/v1alpha:redirect")
	if err != nil {
		t.Fatalf("redirect request: %v", err)
	}
	redirBody, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusFound || resp3.Header.Get("Location") != "https://example.com/target" || string(redirBody) != "redirect-body" {
		t.Fatalf("unexpected 3xx handling: status=%d loc=%q body=%q", resp3.StatusCode, resp3.Header.Get("Location"), redirBody)
	}
}

func TestProxyCloudCodeHTTPNonPinningFallbackAnd64MiBCap(t *testing.T) {
	var dailyCalls, prodCalls atomic.Int32

	daily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dailyCalls.Add(1)
		switch r.URL.Path {
		case "/v1internal:fallback404":
			http.Error(w, "missing on daily", http.StatusNotFound)
		case "/v1internal:fallback401":
			http.Error(w, "unauth on daily", http.StatusUnauthorized)
		case "/v1internal:fallback403":
			http.Error(w, "forbidden on daily", http.StatusForbidden)
		case "/v1internal:fallback503":
			http.Error(w, "unavail on daily", http.StatusServiceUnavailable)
		case "/v1internal:noRetry400":
			http.Error(w, "bad request on daily", http.StatusBadRequest)
		case "/v1internal:noRetry429":
			http.Error(w, "rate limit on daily", http.StatusTooManyRequests)
		case "/v1internal:fetchAvailableModels":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"source":"daily"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer daily.Close()

	prod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prodCalls.Add(1)
		switch r.URL.Path {
		case "/v1internal:fallback404", "/v1internal:fallback401", "/v1internal:fallback403", "/v1internal:fallback503":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"source":"prod"}`))
		case "/v1internal:noRetry400", "/v1internal:noRetry429":
			t.Errorf("prod should NOT be called on %s", r.URL.Path)
			w.WriteHeader(http.StatusOK)
		case "/v1internal:fetchAvailableModels":
			t.Errorf("prod should NOT be called after previous fallback (non-pinning)")
			_, _ = w.Write([]byte(`{"source":"prod-legacy"}`))
		}
	}))
	defer prod.Close()

	proxy := passthrough.NewProxy(nil)
	upstreams := []string{daily.URL, prod.URL}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyCloudCodeHTTP(w, r, upstreams)
	}))
	defer gw.Close()

	// 1. 404 on daily falls back to prod.
	resp, err := http.Post(gw.URL+"/v1internal:fallback404", "application/json", strings.NewReader(`{"req":1}`))
	if err != nil {
		t.Fatalf("fallback404: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `{"source":"prod"}` {
		t.Fatalf("expected 200 from prod fallback, got %d %s", resp.StatusCode, body)
	}

	// 2. Subsequent call MUST still hit daily first (non-pinning).
	resp2, err := http.Post(gw.URL+"/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("fetchAvailableModels: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || string(body2) != `{"source":"daily"}` {
		t.Fatalf("expected daily catalog after fallback, got %d %s", resp2.StatusCode, body2)
	}

	// 3. 401/403/503 also fall back to prod; 400 and 429 do NOT fall back.
	for _, p := range []string{"/v1internal:fallback401", "/v1internal:fallback403", "/v1internal:fallback503"} {
		rFallback, err := http.Post(gw.URL+p, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		b, _ := io.ReadAll(rFallback.Body)
		rFallback.Body.Close()
		if rFallback.StatusCode != http.StatusOK || string(b) != `{"source":"prod"}` {
			t.Fatalf("%s expected 200 from prod, got %d %s", p, rFallback.StatusCode, b)
		}
	}

	resp3, err := http.Post(gw.URL+"/v1internal:noRetry400", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("noRetry400: %v", err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 from daily without fallback, got %d", resp3.StatusCode)
	}
	resp429, err := http.Post(gw.URL+"/v1internal:noRetry429", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("noRetry429: %v", err)
	}
	resp429.Body.Close()
	if resp429.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 from daily without fallback, got %d", resp429.StatusCode)
	}
	if prodCalls.Load() != 4 {
		t.Fatalf("expected prodCalls == 4, got %d", prodCalls.Load())
	}
}

type patternReader struct {
	remaining int64
	offset    int64
}

func (p *patternReader) Read(dst []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(dst))
	if n > p.remaining {
		n = p.remaining
	}
	for i := int64(0); i < n; i++ {
		dst[i] = byte((p.offset + i) * 31)
	}
	p.offset += n
	p.remaining -= n
	return int(n), nil
}

func TestCloudCodeChunkedOverflow64MiBStreamsVerbatimViaMultiReader(t *testing.T) {
	const totalBytes = config.MaxCloudCodeBufferBytes + 128*1024 // 64 MiB + 128 KiB

	// Compute expected SHA-256 streamingly without holding a second 64 MiB buffer.
	h := sha256.New()
	if _, err := io.Copy(h, &patternReader{remaining: totalBytes}); err != nil {
		t.Fatalf("compute expected hash: %v", err)
	}
	wantHash := hex.EncodeToString(h.Sum(nil))

	var gotHash string
	var gotLen atomic.Int64
	var fallbackCalled atomic.Bool

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.New()
		n, err := io.Copy(sum, r.Body)
		if err != nil {
			t.Errorf("upstream read error: %v", err)
		}
		gotLen.Store(n)
		gotHash = hex.EncodeToString(sum.Sum(nil))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalled.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer fallback.Close()

	proxy := passthrough.NewProxy(nil)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyCloudCodeHTTP(w, r, []string{primary.URL, fallback.URL})
	}))
	defer gw.Close()

	// Send with ContentLength = -1 (chunked) using patternReader directly.
	req, err := http.NewRequest(http.MethodPost, gw.URL+"/v1internal:uploadLarge", &patternReader{remaining: totalBytes})
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("chunked >64 MiB POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if fallbackCalled.Load() {
		t.Fatalf("overflowed >64 MiB request must stream directly to primary without fallback retry")
	}
	if gotLen.Load() != totalBytes {
		t.Fatalf("upstream received %d bytes, want %d (boundary truncation!)", gotLen.Load(), totalBytes)
	}
	if gotHash != wantHash {
		t.Fatalf("upstream SHA-256 mismatch: got %s want %s", gotHash, wantHash)
	}
}

func TestProxyAugmentedAcceptEncodingGzipAndRawFailOpenWhenUnmodified(t *testing.T) {
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	gz.Header.Comment = "preserve-exact-compressed-bytes"
	_, _ = gz.Write([]byte(`{"flags":[{"name":"other","boolValue":true}]}`))
	_ = gz.Close()
	rawGzip := gzBuf.Bytes()
	wantRawHash := sha256Hex(rawGzip)

	var seenAcceptEnc string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAcceptEnc = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("X-Orig-Header", "keep-me")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawGzip)
	}))
	defer upstream.Close()

	proxy := passthrough.NewProxy(nil)

	// 1. Unmodified -> returns exact compressed rawGzip bytes + Content-Encoding: gzip untouched.
	gwUnmod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyAugmented(w, r, []string{upstream.URL}, func(plain []byte) ([]byte, bool, error) {
			if !bytes.Contains(plain, []byte(`"other"`)) {
				t.Errorf("rewriter expected gunzipped JSON, got %q", plain)
			}
			return nil, false, nil
		})
	}))
	defer gwUnmod.Close()

	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	req, _ := http.NewRequest(http.MethodGet, gwUnmod.URL+"/v1alpha:fetchConfig", nil)
	req.Header.Set("Accept-Encoding", "br, zstd")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unmodified augmented GET: %v", err)
	}
	gotRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if seenAcceptEnc != "gzip" {
		t.Fatalf("upstream Accept-Encoding = %q, want gzip", seenAcceptEnc)
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip preserved when unmodified, got %q", resp.Header.Get("Content-Encoding"))
	}
	if resp.Header.Get("X-Orig-Header") != "keep-me" {
		t.Fatalf("expected X-Orig-Header preserved")
	}
	if sha256Hex(gotRaw) != wantRawHash {
		t.Fatalf("unmodified response SHA-256 mismatch: got %s want %s", sha256Hex(gotRaw), wantRawHash)
	}

	// 2. Rewriter error -> fails open with exact compressed rawGzip bytes + Content-Encoding: gzip.
	gwErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyAugmented(w, r, []string{upstream.URL}, func(plain []byte) ([]byte, bool, error) {
			return nil, false, errors.New("boom")
		})
	}))
	defer gwErr.Close()
	respErr, err := client.Get(gwErr.URL + "/v1alpha:fetchConfig")
	if err != nil {
		t.Fatalf("fail-open GET: %v", err)
	}
	gotFailOpen, _ := io.ReadAll(respErr.Body)
	respErr.Body.Close()
	if respErr.Header.Get("Content-Encoding") != "gzip" || sha256Hex(gotFailOpen) != wantRawHash {
		t.Fatalf("fail-open did not preserve raw gzip response: ce=%q hash=%s", respErr.Header.Get("Content-Encoding"), sha256Hex(gotFailOpen))
	}

	// 3. Mutated -> strips Content-Encoding and returns uncompressed mutated JSON.
	wantMutated := []byte(`{"flags":[{"name":"mutated","boolValue":true}]}`)
	gwMut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ProxyAugmented(w, r, []string{upstream.URL}, func(plain []byte) ([]byte, bool, error) {
			return wantMutated, true, nil
		})
	}))
	defer gwMut.Close()
	respMut, err := client.Get(gwMut.URL + "/v1internal:listExperiments")
	if err != nil {
		t.Fatalf("mutated GET: %v", err)
	}
	gotMut, _ := io.ReadAll(respMut.Body)
	respMut.Body.Close()
	if got := respMut.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding must be stripped when mutated, got %q", got)
	}
	if !bytes.Equal(gotMut, wantMutated) {
		t.Fatalf("mutated body = %s, want %s", gotMut, wantMutated)
	}
}

func TestGRPCH2BidiStreamTrailersPreserved(t *testing.T) {
	// Mock HTTP/2 TLS gRPC upstream (simulating CloudCode voice-rap StreamVoice)
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("expected HTTP/2 upstream request, got HTTP/%d.%d", r.ProtoMajor, r.ProtoMinor)
		}
		if r.Header.Get("Content-Type") != "application/grpc" {
			t.Errorf("expected application/grpc, got %q", r.Header.Get("Content-Type"))
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Add("Trailer", "Grpc-Status")
		w.Header().Add("Trailer", "Grpc-Message")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}

		// Read first frame BEFORE request body closes (full-duplex check).
		buf := make([]byte, 64)
		n, err := r.Body.Read(buf)
		if err != nil && err != io.EOF {
			t.Errorf("read first frame: %v", err)
			return
		}
		_, _ = w.Write([]byte("echo:" + string(buf[:n])))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}

		// Wait for half-close.
		rest, _ := io.ReadAll(r.Body)
		if len(rest) > 0 {
			_, _ = w.Write([]byte("+" + string(rest)))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}

		w.Header().Set("Grpc-Status", "0")
		w.Header().Set("Grpc-Message", "ok")
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()

	// Build passthrough proxy trusting mock upstream TLS cert.
	tr := passthrough.NewDefaultTransport()
	if upTr, ok := upstream.Client().Transport.(*http.Transport); ok {
		tr.TLSClientConfig = upTr.TLSClientConfig.Clone()
	}
	proxy := passthrough.NewProxy(&http.Client{Timeout: 0, Transport: tr})

	// Serve via tlsdual on 127.0.0.1:0 so HTTP/2 TLS is exercised end-to-end.
	tmp := t.TempDir()
	sysCA := filepath.Join(tmp, "sys.pem")
	_ = os.WriteFile(sysCA, []byte(""), 0o644)
	t.Setenv("SSL_CERT_FILE", sysCA)

	paths, tlsCfg, err := tlsdual.EnsureLocalCerts(filepath.Join(tmp, "certs"))
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dualLn := tlsdual.WrapDualListener(rawLn, tlsCfg)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxy.ProxyGRPC(w, r, upstream.URL)
		}),
		TLSConfig:         tlsCfg,
		WriteTimeout:      0,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(dualLn) }()
	defer srv.Close()

	caPEM, err := os.ReadFile(paths.CACert)
	if err != nil {
		t.Fatalf("read ca.crt: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	h2Client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableCompression: true,
			ForceAttemptHTTP2:  true,
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				NextProtos: []string{"h2"},
			},
		},
	}

	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, "https://"+rawLn.Addr().String()+"/google.internal.cloud.code.v1internal.VoiceService/StreamVoice", pr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")

	go func() {
		_, _ = pw.Write([]byte("chunk1"))
	}()

	resp, err := h2Client.Do(req)
	if err != nil {
		t.Fatalf("h2 gRPC request: %v", err)
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("expected HTTP/2 response, got %s", resp.Proto)
	}

	first := make([]byte, 32)
	n, err := resp.Body.Read(first)
	if err != nil && err != io.EOF {
		t.Fatalf("read first chunk: %v", err)
	}
	if !strings.Contains(string(first[:n]), "echo:chunk1") {
		t.Fatalf("expected echo:chunk1 before half-close, got %q", string(first[:n]))
	}

	_, _ = pw.Write([]byte("chunk2"))
	_ = pw.Close()

	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read remaining body: %v", err)
	}
	combined := string(first[:n]) + string(rest)
	if combined != "echo:chunk1+chunk2" {
		t.Fatalf("combined gRPC stream = %q, want %q", combined, "echo:chunk1+chunk2")
	}
	if got := resp.Trailer.Get("Grpc-Status"); got != "0" {
		t.Fatalf("Grpc-Status trailer = %q, want 0 (all trailers: %+v)", got, resp.Trailer)
	}
	if got := resp.Trailer.Get("Grpc-Message"); got != "ok" {
		t.Fatalf("Grpc-Message trailer = %q, want ok (all trailers: %+v)", got, resp.Trailer)
	}
	if vals := resp.Trailer.Values("Grpc-Status"); len(vals) != 1 {
		t.Fatalf("expected single Grpc-Status trailer value, got %v", vals)
	}
}
