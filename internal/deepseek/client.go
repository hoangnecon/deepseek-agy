package deepseek

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

const (
	maxErrorBodyBytes     = 1 << 20
	maxResponseBodyBytes  = 64 << 20
	streamScannerInitSize = 64 * 1024
	streamScannerMaxSize  = 8 * 1024 * 1024
)

// UpstreamError represents a non-2xx HTTP error response from DeepSeek with secrets redacted.
type UpstreamError struct {
	StatusCode int
	Envelope   *ErrorEnvelope
	RawBody    string
	RetryAfter string
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Envelope != nil && e.Envelope.Error.Message != "" {
		if e.Envelope.Error.Type != "" {
			return fmt.Sprintf("deepseek upstream HTTP %d (%s): %s", e.StatusCode, e.Envelope.Error.Type, e.Envelope.Error.Message)
		}
		return fmt.Sprintf("deepseek upstream HTTP %d: %s", e.StatusCode, e.Envelope.Error.Message)
	}
	if e.RawBody != "" {
		return fmt.Sprintf("deepseek upstream HTTP %d: %s", e.StatusCode, e.RawBody)
	}
	return fmt.Sprintf("deepseek upstream HTTP %d (%s)", e.StatusCode, http.StatusText(e.StatusCode))
}

// StreamEvent represents one decoded item from a DeepSeek SSE stream.
type StreamEvent struct {
	Chunk     *StreamChunk
	KeepAlive bool
	Done      bool
}

// Client communicates with DeepSeek's OpenAI-compatible HTTP/SSE endpoints.
type Client struct {
	baseURL      string
	apiKey       config.SecretString
	idleWatchdog time.Duration
	httpClient   *http.Client
}

// NewClient constructs a DeepSeek API client configured for keep-alive-aware streaming.
func NewClient(baseURL string, apiKey config.SecretString, idleWatchdog time.Duration) *Client {
	if idleWatchdog <= 0 {
		idleWatchdog = config.DefaultIdleWatchdog
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSClientConfig:       tlsdual.ClientTLSConfigFromEnv(),
		ForceAttemptHTTP2:     true,
		ResponseHeaderTimeout: idleWatchdog,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
	}
	return &Client{
		baseURL:      strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:       apiKey,
		idleWatchdog: idleWatchdog,
		httpClient: &http.Client{
			Timeout:   0,
			Transport: transport,
		},
	}
}

// ListModels queries GET /models and decodes available DeepSeek model capabilities.
func (c *Client) ListModels(ctx context.Context) (*ModelsResponse, error) {
	body, err := c.doSuccessJSON(ctx, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, err
	}
	var out ModelsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode deepseek /models response: %w", err)
	}
	return &out, nil
}

// GetBalance queries GET /user/balance and decodes the account balance snapshot.
// DeepSeek reports amounts as decimal strings per currency; an unavailable account still
// returns HTTP 200 with is_available false.
func (c *Client) GetBalance(ctx context.Context) (*BalanceResponse, error) {
	body, err := c.doSuccessJSON(ctx, http.MethodGet, "/user/balance", nil)
	if err != nil {
		return nil, err
	}
	var out BalanceResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode deepseek /user/balance response: %w", err)
	}
	return &out, nil
}

// CreateChatCompletion performs a unary POST /chat/completions call.
func (c *Client) CreateChatCompletion(ctx context.Context, req ChatCompletionRequest) (*ChatCompletionResponse, error) {
	req.Stream = false
	req.StreamOptions = nil

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completion request: %w", err)
	}
	body, err := c.doSuccessJSON(ctx, http.MethodPost, "/chat/completions", payload)
	if err != nil {
		return nil, err
	}
	var out ChatCompletionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode chat completion response: %w", err)
	}
	return &out, nil
}

// StreamChatCompletion performs a streaming POST /chat/completions call and invokes onEvent
// for each SSE chunk, keep-alive comment, or [DONE] sentinel.
func (c *Client) StreamChatCompletion(ctx context.Context, req ChatCompletionRequest, onEvent func(StreamEvent) error) error {
	if onEvent == nil {
		return errors.New("onEvent callback is required")
	}
	req.Stream = true
	if req.StreamOptions == nil {
		req.StreamOptions = &StreamOptions{IncludeUsage: true}
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal streaming chat completion request: %w", err)
	}

	return c.withWatchdogRequest(ctx, http.MethodPost, "/chat/completions", payload, true, func(resp *http.Response, body io.Reader, stopTimer func()) error {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			stopTimer()
			return c.readUpstreamError(resp)
		}

		scanner := bufio.NewScanner(body)
		scanner.Buffer(make([]byte, streamScannerInitSize), streamScannerMaxSize)

		for scanner.Scan() {
			line := strings.TrimSuffix(scanner.Text(), "\r")
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, ":") {
				if err := onEvent(StreamEvent{KeepAlive: true}); err != nil {
					return err
				}
				continue
			}
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				return onEvent(StreamEvent{Done: true})
			}
			if data == "" {
				continue
			}
			var chunk StreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return fmt.Errorf("decode deepseek SSE chunk: %s", config.RedactSecrets(err.Error(), c.apiKey))
			}
			if err := onEvent(StreamEvent{Chunk: &chunk}); err != nil {
				return err
			}
		}

		stopTimer()
		return scanner.Err()
	})
}

// DoRawJSON sends a raw HTTP request to a DeepSeek path and returns status code and body
// without converting 4xx/5xx responses into Go errors (used by live smoke probes).
func (c *Client) DoRawJSON(ctx context.Context, method, path string, payload []byte) (int, []byte, error) {
	var statusCode int
	var rawBody []byte
	err := c.withWatchdogRequest(ctx, method, path, payload, false, func(resp *http.Response, body io.Reader, stopTimer func()) error {
		statusCode = resp.StatusCode
		data, readErr := io.ReadAll(io.LimitReader(body, maxResponseBodyBytes))
		stopTimer()
		if readErr != nil {
			return readErr
		}
		rawBody = data
		return nil
	})
	return statusCode, rawBody, err
}

func (c *Client) doSuccessJSON(ctx context.Context, method, path string, payload []byte) ([]byte, error) {
	var out []byte
	err := c.withWatchdogRequest(ctx, method, path, payload, false, func(resp *http.Response, body io.Reader, stopTimer func()) error {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			stopTimer()
			return c.readUpstreamError(resp)
		}
		data, readErr := io.ReadAll(io.LimitReader(body, maxResponseBodyBytes))
		stopTimer()
		if readErr != nil {
			return readErr
		}
		out = data
		return nil
	})
	return out, err
}

func (c *Client) withWatchdogRequest(
	ctx context.Context,
	method, path string,
	payload []byte,
	acceptSSE bool,
	handle func(resp *http.Response, body io.Reader, stopTimer func()) error,
) error {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Cancel in-flight request/body reads if no headers or bytes arrive within idleWatchdog;
	// every read chunk resets this timer so `: keep-alive` comments keep queued requests alive.
	var timedOut atomic.Bool
	timer := time.AfterFunc(c.idleWatchdog, func() {
		timedOut.Store(true)
		cancel()
	})
	defer timer.Stop()

	resp, err := c.openRequest(reqCtx, method, path, payload, acceptSSE)
	if err != nil {
		if timedOut.Load() && ctx.Err() == nil {
			return fmt.Errorf("deepseek request idle timeout after %s", c.idleWatchdog)
		}
		return err
	}
	defer resp.Body.Close()

	timer.Reset(c.idleWatchdog)
	reader := &watchdogReader{r: resp.Body, timer: timer, timeout: c.idleWatchdog}
	err = handle(resp, reader, func() { timer.Stop() })
	if err != nil {
		if timedOut.Load() && ctx.Err() == nil {
			return fmt.Errorf("deepseek stream idle timeout after %s", c.idleWatchdog)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !c.apiKey.IsEmpty() && strings.Contains(err.Error(), c.apiKey.Raw()) {
			return fmt.Errorf("%s", config.RedactSecrets(err.Error(), c.apiKey))
		}
		return err
	}
	return nil
}

func (c *Client) openRequest(ctx context.Context, method, path string, payload []byte, acceptSSE bool) (*http.Response, error) {
	targetURL := c.baseURL + "/" + strings.TrimLeft(path, "/")
	var bodyReader io.Reader
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build deepseek request: %s", config.RedactSecrets(err.Error(), c.apiKey))
	}
	if !c.apiKey.IsEmpty() {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey.Raw())
	}
	if payload != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if acceptSSE {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("deepseek HTTP %s %s: %s", method, path, config.RedactSecrets(err.Error(), c.apiKey))
	}
	return resp, nil
}

func (c *Client) readUpstreamError(resp *http.Response) *UpstreamError {
	rawBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	safeRaw := config.RedactSecrets(string(rawBytes), c.apiKey)

	var env ErrorEnvelope
	var envPtr *ErrorEnvelope
	if err := json.Unmarshal(rawBytes, &env); err == nil && (env.Error.Message != "" || env.Error.Type != "" || env.Error.Code != "") {
		env.Error.Message = config.RedactSecrets(env.Error.Message, c.apiKey)
		env.Error.Type = config.RedactSecrets(env.Error.Type, c.apiKey)
		env.Error.Param = config.RedactSecrets(env.Error.Param, c.apiKey)
		env.Error.Code = config.RedactSecrets(env.Error.Code, c.apiKey)
		envPtr = &env
	}

	return &UpstreamError{
		StatusCode: resp.StatusCode,
		Envelope:   envPtr,
		RawBody:    safeRaw,
		RetryAfter: resp.Header.Get("Retry-After"),
	}
}

type watchdogReader struct {
	r       io.Reader
	timer   *time.Timer
	timeout time.Duration
}

func (w *watchdogReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.timer.Reset(w.timeout)
	}
	return n, err
}
