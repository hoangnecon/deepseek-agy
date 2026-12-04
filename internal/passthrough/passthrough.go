package passthrough

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

const streamChunkSize = 16 * 1024

// ResponseRewriter inspects a decoded JSON response body for an augmented
// endpoint and returns modified JSON bytes with mutated=true only when changes
// were applied.
type ResponseRewriter func(rawBody []byte) (outBody []byte, mutated bool, err error)

// Proxy forwards HTTP and HTTP/2 gRPC traffic while preserving byte-for-byte
// identity on native passthrough routes.
type Proxy struct {
	client *http.Client
}

// NewDefaultTransport builds the shared passthrough transport with automatic
// compression disabled so Accept-Encoding and Content-Encoding pass through verbatim.
func NewDefaultTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSClientConfig:       tlsdual.ClientTLSConfigFromEnv(),
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 180 * time.Second,
	}
}

// NewProxy constructs a Proxy using httpClient or a lossless default client when nil.
func NewProxy(httpClient *http.Client) *Proxy {
	if httpClient == nil {
		return &Proxy{
			client: &http.Client{
				Timeout:       0,
				CheckRedirect: noFollowRedirect,
				Transport:     NewDefaultTransport(),
			},
		}
	}
	cloned := *httpClient
	if cloned.CheckRedirect == nil {
		cloned.CheckRedirect = noFollowRedirect
	}
	return &Proxy{client: &cloned}
}

func noFollowRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// ProxyDirect streams a single-upstream HTTP request and response without
// buffering request or response bodies.
func (p *Proxy) ProxyDirect(w http.ResponseWriter, r *http.Request, baseURL string) {
	if strings.TrimSpace(baseURL) == "" {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "no upstream configured")
		return
	}
	var body io.Reader
	cl := r.ContentLength
	if r.Body != nil && r.Body != http.NoBody {
		body = r.Body
	} else {
		cl = 0
	}
	p.doStreamingDirect(w, r, baseURL, body, cl)
}

// ProxyCloudCodeHTTP proxies CloudCode HTTP traffic with non-pinning fallback
// across upstreams up to a 64 MiB buffer; payloads exceeding 64 MiB stream
// verbatim to upstreams[0] without truncation.
func (p *Proxy) ProxyCloudCodeHTTP(w http.ResponseWriter, r *http.Request, upstreams []string) {
	if len(upstreams) == 0 {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "no upstream configured")
		return
	}
	if r.ContentLength > config.MaxCloudCodeBufferBytes {
		p.ProxyDirect(w, r, upstreams[0])
		return
	}

	var buf []byte
	if r.Body != nil && r.Body != http.NoBody {
		var err error
		buf, err = io.ReadAll(io.LimitReader(r.Body, config.MaxCloudCodeBufferBytes+1))
		if err != nil {
			gemini.WriteError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "failed to read request body: "+err.Error())
			return
		}
		if int64(len(buf)) > config.MaxCloudCodeBufferBytes {
			combined := io.MultiReader(bytes.NewReader(buf), r.Body)
			p.doStreamingDirect(w, r, upstreams[0], combined, -1)
			return
		}
	}

	resp, err := p.doBufferedWithFallback(r, upstreams, buf, true, false)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "upstream error: "+err.Error())
		return
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)
	streamResponseBody(w, resp.Body)
	copyTrailers(w.Header(), resp.Trailer)
}

// ProxyAugmented forwards one of the augmented catalog/experiment/config routes
// with Accept-Encoding: gzip, inspects decompressed JSON via rewriter, fails
// open with original raw bytes and headers when unmodified or on decode failure,
// and strips Content-Encoding only when rewriter mutates the JSON.
func (p *Proxy) ProxyAugmented(w http.ResponseWriter, r *http.Request, upstreams []string, rewriter ResponseRewriter) {
	if len(upstreams) == 0 {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "no upstream configured")
		return
	}
	if r.ContentLength > config.MaxCloudCodeBufferBytes {
		gemini.WriteError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request body exceeds maximum size")
		return
	}

	var reqBody []byte
	if r.Body != nil && r.Body != http.NoBody {
		var err error
		reqBody, err = io.ReadAll(io.LimitReader(r.Body, config.MaxCloudCodeBufferBytes+1))
		if err != nil {
			gemini.WriteError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "failed to read request body: "+err.Error())
			return
		}
		if int64(len(reqBody)) > config.MaxCloudCodeBufferBytes {
			gemini.WriteError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request body exceeds maximum size")
			return
		}
	}

	resp, err := p.doBufferedWithFallback(r, upstreams, reqBody, false, true)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "upstream error: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		copyResponseHeaders(w.Header(), resp.Header, false)
		w.WriteHeader(resp.StatusCode)
		streamResponseBody(w, resp.Body)
		return
	}

	rawRespBody, err := io.ReadAll(io.LimitReader(resp.Body, config.MaxAugmentedRespBytes+1))
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "failed to read upstream response: "+err.Error())
		return
	}
	if int64(len(rawRespBody)) > config.MaxAugmentedRespBytes {
		copyResponseHeaders(w.Header(), resp.Header, false)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawRespBody)
		streamResponseBody(w, resp.Body)
		return
	}

	if rewriter != nil {
		if plainBody, ok := decodeAugmentedBody(rawRespBody, resp.Header.Get("Content-Encoding")); ok {
			if outBody, mutated, rerr := rewriter(plainBody); rerr == nil && mutated {
				copyResponseHeaders(w.Header(), resp.Header, true)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(outBody)
				return
			}
		}
	}

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rawRespBody)
}

// ProxyGRPC streams bidirectional HTTP/2 gRPC requests and responses without
// buffering and propagates HTTP/2 trailers via http.TrailerPrefix.
func (p *Proxy) ProxyGRPC(w http.ResponseWriter, r *http.Request, baseURL string) {
	if strings.TrimSpace(baseURL) == "" {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "no upstream configured")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	targetURL := strings.TrimRight(baseURL, "/") + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "grpc request error: "+err.Error())
		return
	}
	req.ContentLength = -1
	copyForwardHeaders(req.Header, r.Header, true)

	resp, err := p.client.Do(req)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "grpc upstream error: "+err.Error())
		return
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}

	streamResponseBody(w, resp.Body)
	copyTrailers(w.Header(), resp.Trailer)
}

func (p *Proxy) doStreamingDirect(w http.ResponseWriter, r *http.Request, baseURL string, body io.Reader, contentLength int64) {
	targetURL := strings.TrimRight(baseURL, "/") + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, body)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "upstream request error: "+err.Error())
		return
	}
	if body == nil {
		req.ContentLength = 0
	} else {
		req.ContentLength = contentLength
	}
	copyForwardHeaders(req.Header, r.Header, true)

	resp, err := p.client.Do(req)
	if err != nil {
		gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", "upstream error: "+err.Error())
		return
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)
	streamResponseBody(w, resp.Body)
	copyTrailers(w.Header(), resp.Trailer)
}

func (p *Proxy) doBufferedWithFallback(
	r *http.Request,
	upstreams []string,
	body []byte,
	preserveEncoding bool,
	overrideAcceptGzip bool,
) (*http.Response, error) {
	var lastResp *http.Response
	var lastErr error

	for idx, base := range upstreams {
		targetURL := strings.TrimRight(base, "/") + r.URL.RequestURI()
		var bodyReader io.Reader
		if len(body) > 0 {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bodyReader)
		if err != nil {
			if lastResp != nil {
				lastResp.Body.Close()
			}
			return nil, err
		}
		copyForwardHeaders(req.Header, r.Header, preserveEncoding)
		if overrideAcceptGzip {
			req.Header.Set("Accept-Encoding", "gzip")
		}

		resp, err := p.client.Do(req)
		if err != nil {
			lastErr = err
			if r.Context().Err() != nil {
				break
			}
			continue
		}

		if idx < len(upstreams)-1 && isRetryableUpstreamStatus(resp.StatusCode) {
			if lastResp != nil {
				lastResp.Body.Close()
			}
			lastResp = resp
			continue
		}

		if lastResp != nil {
			lastResp.Body.Close()
		}
		return resp, nil
	}

	if lastResp != nil {
		return lastResp, nil
	}
	return nil, lastErr
}

func isRetryableUpstreamStatus(code int) bool {
	return code == http.StatusUnauthorized ||
		code == http.StatusForbidden ||
		code == http.StatusNotFound ||
		code >= http.StatusInternalServerError
}

func decodeAugmentedBody(raw []byte, contentEncoding string) ([]byte, bool) {
	ce := strings.TrimSpace(contentEncoding)
	if ce == "" || strings.EqualFold(ce, "identity") {
		return raw, true
	}
	if !strings.EqualFold(ce, "gzip") {
		return nil, false
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	defer gz.Close()
	decoded, err := io.ReadAll(io.LimitReader(gz, config.MaxAugmentedRespBytes+1))
	if err != nil || int64(len(decoded)) > config.MaxAugmentedRespBytes {
		return nil, false
	}
	if err := gz.Close(); err != nil {
		return nil, false
	}
	return decoded, true
}

func copyForwardHeaders(dst, src http.Header, preserveEncoding bool) {
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "host", "connection", "keep-alive", "proxy-connection", "content-length", "transfer-encoding", "upgrade", "te":
			continue
		case "accept-encoding":
			if !preserveEncoding {
				continue
			}
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header, stripEncoding bool) {
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "connection", "content-length", "transfer-encoding":
			continue
		case "content-encoding":
			if stripEncoding {
				continue
			}
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyTrailers(dst, src http.Header) {
	for k, vals := range src {
		for _, v := range vals {
			dst.Add(http.TrailerPrefix+k, v)
		}
	}
}

func streamResponseBody(w http.ResponseWriter, body io.Reader) {
	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, streamChunkSize)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
